// Package store keeps the paper engine's accounts, and those of shadow and
// live trading, in Postgres.
package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Store is one connection to the database, not a pool, because a lock on an
// account belongs to the connection that took it. It is not safe for
// concurrent use.
type Store struct {
	conn *pgx.Conn
}

// Open connects to the database and migrates it. Its errors never hold the
// URL or any part of it.
func Open(ctx context.Context, url string) (*Store, error) {
	conn, err := openAt(ctx, url, paperSeries)
	if err != nil {
		return nil, err
	}
	return &Store{conn: conn}, nil
}

// openAt connects and brings one series of tables to its newest version.
func openAt(ctx context.Context, url string, tables series) (*pgx.Conn, error) {
	conn, err := dial(ctx, url, nil)
	if err != nil {
		return nil, err
	}
	all, err := tables.files()
	if err == nil {
		err = tables.migrate(ctx, conn, all)
	}
	if err != nil {
		_ = conn.Close(ctx) // the first error says more
		return nil, err
	}
	return conn, nil
}

// dial connects, with settings for the session.
func dial(ctx context.Context, url string, settings map[string]string) (*pgx.Conn, error) {
	// pgx would take an empty URL as the local default database.
	if url == "" {
		return nil, errors.New("store: the database URL is empty")
	}
	config, err := pgx.ParseConfig(url)
	if err != nil {
		// The error holds the URL, and hides a password only if it can
		// tell where the password is.
		return nil, errors.New("store: the database URL is not valid")
	}
	for name, value := range settings {
		config.RuntimeParams[name] = value
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return nil, connectError(ctx, err)
	}
	return conn, nil
}

// connectError says why a connection failed without the parts of the URL
// that pgx puts in the error. A password with a "/" in it can end up as the
// port or the database name, so those are not safe to show either.
func connectError(ctx context.Context, err error) error {
	const text = "store: cannot connect to the database"
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w", text, ctx.Err())
	}
	var refused *pgconn.PgError
	if errors.As(err, &refused) {
		return fmt.Errorf("%s: the server refused with SQLSTATE %s", text, refused.Code)
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return fmt.Errorf("%s: the host name did not resolve", text)
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Errorf("%s: %w", text, errno)
	}
	return errors.New(text)
}

// Close closes the connection.
func (s *Store) Close(ctx context.Context) error {
	return s.conn.Close(ctx)
}

// Broken reports whether the connection is gone, for example because the
// server restarted or the computer slept. A new Store can then try again what
// failed. If it is not, the failure would only repeat itself.
func (s *Store) Broken() bool {
	return s.conn.IsClosed()
}

// Account loads the account. If it does not exist, it is created with
// capital and checked up to now, which must be a full hour: the engine goes
// on from there hour by hour. Both are used only for a new account.
//
// It refuses an account of another market: its position would be valued at the
// wrong prices.
func (s *Store) Account(ctx context.Context, id string, marketID int, capital float64, now time.Time) (paper.State, error) {
	account, err := s.loadFor(ctx, id, marketID)
	if !errors.Is(err, pgx.ErrNoRows) {
		return account, err
	}
	if !(capital > 0) || math.IsInf(capital, 0) {
		return paper.State{}, errors.New("store: the initial capital is not a positive number")
	}
	if !now.Truncate(time.Hour).Equal(now) {
		return paper.State{}, fmt.Errorf("store: a new account must start on the hour, not at %s", now.UTC().Format(time.RFC3339Nano))
	}
	// Another process may have created it since the load; then that one counts.
	_, err = s.conn.Exec(ctx, `
		INSERT INTO accounts (id, market_id, initial_capital, wallet, checked_to, created_at)
		VALUES ($1, $4, $2, $2, $3, $3)
		ON CONFLICT (id) DO NOTHING`, id, capital, now, marketID)
	if err != nil {
		return paper.State{}, hideRow(fmt.Errorf("store: creating the account: %w", err))
	}
	return s.loadFor(ctx, id, marketID)
}

// loadFor is load with a check of the market.
func (s *Store) loadFor(ctx context.Context, id string, marketID int) (paper.State, error) {
	var stored int
	if err := s.conn.QueryRow(ctx, "SELECT market_id FROM accounts WHERE id = $1", id).Scan(&stored); err != nil {
		return paper.State{}, fmt.Errorf("store: loading the account: %w", err)
	}
	if stored != marketID {
		return paper.State{}, fmt.Errorf("store: the account trades market %d, not %d: use a new account", stored, marketID)
	}
	return s.load(ctx, id)
}

// hideRow keeps the text of an error from Postgres and drops the rest: its
// details can hold a whole row, money included.
func hideRow(err error) error {
	var refused *pgconn.PgError
	if errors.As(err, &refused) {
		return errors.New(err.Error())
	}
	return err
}

// load reads an account and its open position. The error wraps
// pgx.ErrNoRows if there is no such account.
func (s *Store) load(ctx context.Context, id string) (paper.State, error) {
	var a paper.State
	var lastBoundary, openedAt *time.Time
	var direction *int
	var quantity, entry *float64
	err := s.conn.QueryRow(ctx, `
		SELECT a.wallet, a.checked_to, a.last_boundary, p.direction, p.quantity, p.entry, p.opened_at
		FROM accounts a
		LEFT JOIN positions p ON p.account_id = a.id AND p.closed_at IS NULL
		WHERE a.id = $1`, id).
		Scan(&a.Wallet, &a.CheckedTo, &lastBoundary, &direction, &quantity, &entry, &openedAt)
	if err != nil {
		return paper.State{}, fmt.Errorf("store: loading the account: %w", err)
	}
	a.CheckedTo = a.CheckedTo.UTC()
	if lastBoundary != nil {
		a.LastBoundary = lastBoundary.UTC()
	}
	if openedAt != nil {
		a.Position = paper.Position{Direction: *direction, Quantity: *quantity, Entry: *entry, OpenedAt: openedAt.UTC()}
	}
	return a, nil
}
