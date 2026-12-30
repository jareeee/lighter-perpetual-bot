package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// ErrLocked means another process runs the account.
var ErrLocked = errors.New("store: another process has the account's lock")

// ErrConflict means the stored account is not the one the step started from.
var ErrConflict = errors.New("store: the stored account is not in the state the step started from")

// accountLock is the class of the locks on accounts. Locks with a class
// never collide with those without one, such as the migration lock.
const accountLock int32 = 1

// Lock makes this store the only one that may run the account, until Close
// or the end of the process. It does not wait: if another one has the lock,
// it returns ErrLocked. After a Close, Postgres can take a moment to let go.
func (s *Store) Lock(ctx context.Context, id string) error {
	return lock(ctx, s.conn, accountLock, id)
}

func lock(ctx context.Context, conn *pgx.Conn, class int32, id string) error {
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1, hashtext($2))", class, id).Scan(&locked); err != nil {
		return fmt.Errorf("store: locking the account: %w", err)
	}
	if !locked {
		return ErrLocked
	}
	return nil
}

// Write stores one step of the engine, all of it or nothing: the events, in
// order, and the state after them. Writing a step again does nothing, so
// after an error that leaves it open whether the step was stored, the same
// call can be repeated. If the stored account is neither at before nor at
// after this step, the error is ErrConflict.
//
// It refuses a time with a fraction of a microsecond, which Postgres cannot
// keep.
func (s *Store) Write(ctx context.Context, id, strategySHA256 string, before, after paper.State, events []paper.Events) error {
	return hideRow(pgx.BeginTxFunc(ctx, s.conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		w := writer{ctx: ctx, tx: tx}
		started := w.exec("the account", `
			UPDATE accounts SET wallet = $2, checked_to = $3, last_boundary = $4
			WHERE id = $1 AND wallet = $5 AND checked_to = $6 AND last_boundary IS NOT DISTINCT FROM $7`,
			id, after.Wallet, after.CheckedTo, orNull(after.LastBoundary),
			before.Wallet, before.CheckedTo, orNull(before.LastBoundary))
		if w.err != nil {
			return w.err
		}
		if started == 0 {
			return s.checkWritten(ctx, id, after, events)
		}
		for _, ev := range events {
			w.events(id, strategySHA256, ev)
		}
		if w.err != nil {
			return w.err
		}
		stored, err := s.load(ctx, id)
		if err == nil && stored != inUTC(after) {
			err = errors.New("store: the step's events do not lead to the state after it")
		}
		return err
	}))
}

// checkWritten returns nil if the step is already stored, else ErrConflict.
func (s *Store) checkWritten(ctx context.Context, id string, after paper.State, events []paper.Events) error {
	stored, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	if stored != inUTC(after) {
		return ErrConflict
	}
	var keys []string
	var boundaries []time.Time
	for _, ev := range events {
		for _, f := range ev.Fundings {
			keys = append(keys, fundingKey(f))
		}
		for _, f := range ev.Fills {
			keys = append(keys, fillKey(f))
		}
		if ev.Decision != nil {
			boundaries = append(boundaries, ev.Decision.Boundary)
		}
	}
	var found int
	err = s.conn.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM fills WHERE account_id = $1 AND event_key = ANY ($2))
		     + (SELECT count(*) FROM funding_events WHERE account_id = $1 AND event_key = ANY ($2))
		     + (SELECT count(*) FROM decisions WHERE account_id = $1 AND boundary = ANY ($3))`,
		id, keys, boundaries).Scan(&found)
	if err != nil {
		return fmt.Errorf("store: looking for the step: %w", err)
	}
	if found != len(keys)+len(boundaries) {
		return ErrConflict
	}
	return nil
}

// A key names an event for good: a position opens and closes once, and an
// hour has one payment.
func fillKey(f paper.Fill) string {
	return string(f.Action) + ":" + f.OpenedAt.UTC().Format(time.RFC3339Nano)
}

func fundingKey(f paper.FundingEvent) string {
	return "funding:" + f.At.UTC().Format(time.RFC3339)
}

// writer runs the statements of one step. After the first error it does
// nothing more.
type writer struct {
	ctx context.Context
	tx  pgx.Tx
	err error
}

// events writes the payments before the fills: a position that closes pays
// first.
func (w *writer) events(id, strategySHA256 string, ev paper.Events) {
	for _, f := range ev.Fundings {
		w.exec("a funding payment", "INSERT INTO funding_events (account_id, event_key, opened_at, at, long_pays, payment, wallet) VALUES ($1, $2, $3, $4, $5, $6, $7)",
			id, fundingKey(f), f.OpenedAt, f.At, f.LongPays, f.Payment, f.Wallet)
	}
	for _, f := range ev.Fills {
		if f.Action == paper.Opened {
			w.exec("a position", "INSERT INTO positions (account_id, opened_at, direction, quantity, entry) VALUES ($1, $2, $3, $4, $5)",
				id, f.OpenedAt, f.Direction, f.Quantity, f.Price)
		} else if w.exec("a closed position", "UPDATE positions SET closed_at = $3, close_action = $4 WHERE account_id = $1 AND opened_at = $2 AND closed_at IS NULL",
			id, f.OpenedAt, f.At, string(f.Action)) == 0 && w.err == nil {
			w.err = errors.New("store: the position to close is not open")
		}
		w.exec("a fill", "INSERT INTO fills (account_id, event_key, opened_at, action, at, direction, quantity, price, pnl, fee, wallet) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)",
			id, fillKey(f), f.OpenedAt, string(f.Action), f.At, f.Direction, f.Quantity, f.Price, f.PnL, f.Fee, f.Wallet)
	}
	if v := ev.Valuation; v != nil {
		// Lighter caches its prices, so two steps can see the same one.
		w.exec("a valuation", "INSERT INTO equity_snapshots (account_id, at, reason, wallet, unrealized, mark) VALUES ($1, $2, 'check', $3, $4, $5) ON CONFLICT DO NOTHING",
			id, v.At, v.Wallet, v.Unrealized, v.Price)
	}
	if d := ev.Decision; d != nil && d.Reason != "" {
		w.exec("a missed decision", "INSERT INTO decisions (account_id, boundary, strategy_sha256, reason, decided_at) VALUES ($1, $2, $3, $4, now())",
			id, d.Boundary, strategySHA256, d.Reason)
	} else if d != nil {
		w.exec("a decision", "INSERT INTO decisions (account_id, boundary, strategy_sha256, direction, settled_close, fill_price, decided_at) VALUES ($1, $2, $3, $4, $5, $6, $7)",
			id, d.Boundary, strategySHA256, d.Direction, d.Close, d.Price, d.At)
	}
}

// exec returns how many rows the statement changed.
func (w *writer) exec(what, sql string, args ...any) int64 {
	if w.err != nil {
		return 0
	}
	for _, arg := range args {
		if t, ok := arg.(time.Time); ok && !t.Truncate(time.Microsecond).Equal(t) {
			w.err = fmt.Errorf("store: writing %s: the time %s is not a whole microsecond", what, t.UTC().Format(time.RFC3339Nano))
			return 0
		}
	}
	tag, err := w.tx.Exec(w.ctx, sql, args...)
	if err != nil {
		w.err = fmt.Errorf("store: writing %s: %w", what, err)
	}
	return tag.RowsAffected()
}

// orNull turns the zero time into NULL.
func orNull(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

// inUTC makes a state comparable with a loaded one.
func inUTC(s paper.State) paper.State {
	s.CheckedTo, s.LastBoundary, s.Position.OpenedAt = s.CheckedTo.UTC(), s.LastBoundary.UTC(), s.Position.OpenedAt.UTC()
	return s
}
