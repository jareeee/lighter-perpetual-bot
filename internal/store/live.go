package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Live is a connection for shadow and live trading. Like Store, it is one
// connection and not safe for concurrent use.
//
// Each of its writes can be repeated: after an error that leaves it open
// whether the write was stored, the same call gives the same result. A write
// that contradicts what is stored is ErrConflict.
type Live struct {
	conn *pgx.Conn
}

// OpenLive connects to the database and migrates the tables of shadow and
// live trading, and no others. Its errors never hold the URL or any part of
// it.
func OpenLive(ctx context.Context, url string) (*Live, error) {
	conn, err := openAt(ctx, url, liveSeries)
	if err != nil {
		return nil, err
	}
	return &Live{conn: conn}, nil
}

// Close closes the connection.
func (l *Live) Close(ctx context.Context) error {
	return l.conn.Close(ctx)
}

// Broken is Store.Broken.
func (l *Live) Broken() bool {
	return l.conn.IsClosed()
}

// liveLock is the class of the locks on live accounts, next to accountLock.
const liveLock int32 = 2

// Lock is Store.Lock for a live account.
func (l *Live) Lock(ctx context.Context, account string) error {
	return lock(ctx, l.conn, liveLock, account)
}

// LiveAccount is an account of shadow or live trading.
type LiveAccount struct {
	ID       string
	Mode     string // "shadow", "testnet" or "mainnet"
	MarketID int
	// What a step and a tick are. The stored sizes and prices depend on them.
	SizeDecimals, PriceDecimals int
	InitialEquity               float64 // of a shadow account, else 0
	CreatedAt                   time.Time
}

// Account loads the account, or creates it as given. The initial equity and
// the time are used only for a new account. It refuses an account with
// another mode, market or decimals.
func (l *Live) Account(ctx context.Context, a LiveAccount) (LiveAccount, error) {
	err := l.write(ctx, func(w *writer) {
		w.exec("the account", `
			INSERT INTO live_accounts (id, mode, market_id, size_decimals, price_decimals, initial_equity, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (id) DO NOTHING`,
			a.ID, a.Mode, a.MarketID, a.SizeDecimals, a.PriceDecimals, unless(a.InitialEquity == 0, a.InitialEquity), a.CreatedAt)
	})
	if err != nil {
		return LiveAccount{}, err
	}
	stored := LiveAccount{ID: a.ID}
	err = l.conn.QueryRow(ctx, `
		SELECT mode, market_id, size_decimals, price_decimals, coalesce(initial_equity, 0), created_at
		FROM live_accounts WHERE id = $1`, a.ID).
		Scan(&stored.Mode, &stored.MarketID, &stored.SizeDecimals, &stored.PriceDecimals, &stored.InitialEquity, &stored.CreatedAt)
	if err != nil {
		return LiveAccount{}, fmt.Errorf("store: loading the account: %w", err)
	}
	if stored.Mode != a.Mode || stored.MarketID != a.MarketID || stored.SizeDecimals != a.SizeDecimals || stored.PriceDecimals != a.PriceDecimals {
		return LiveAccount{}, errors.New("store: the stored account has another mode or market, or its market has other decimals now: use a new account")
	}
	stored.CreatedAt = stored.CreatedAt.UTC()
	return stored, nil
}

// unless returns NULL if null is true, else v.
func unless(null bool, v any) any {
	if null {
		return nil
	}
	return v
}

// write runs statements that are stored all together or not at all.
func (l *Live) write(ctx context.Context, do func(*writer)) error {
	return hideRow(pgx.BeginTxFunc(ctx, l.conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		w := writer{ctx: ctx, tx: tx}
		do(&w)
		return w.err
	}))
}
