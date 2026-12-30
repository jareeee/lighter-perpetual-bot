package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Decide stores the outcome of a boundary. d.At must be set, also if there is
// no decision.
func (l *Live) Decide(ctx context.Context, account, strategySHA256 string, d paper.Decision) error {
	none := d.Reason != ""
	return l.write(ctx, func(w *writer) {
		w.once("a decision", "live_decisions", "account_id, boundary, strategy_sha256, direction, reason, settled_close, price, decided_at",
			account, d.Boundary, strategySHA256, unless(none, d.Direction), unless(!none, d.Reason), unless(none, d.Close), unless(none, d.Price), d.At)
	})
}

// SetTarget stores the newest target of a boundary that has a decision.
func (l *Live) SetTarget(ctx context.Context, account string, boundary time.Time, target int64, reason live.Reason, equity float64) error {
	return l.write(ctx, func(w *writer) {
		if w.exec("a target", "UPDATE live_decisions SET target = $3, target_reason = $4, equity = $5 WHERE account_id = $1 AND boundary = $2",
			account, boundary, target, unless(reason == "", string(reason)), equity) == 0 && w.err == nil {
			w.err = ErrConflict
		}
	})
}

// Intend stores an order that is about to be sent.
func (l *Live) Intend(ctx context.Context, account, mode string, i live.Intent) error {
	unsigned := i.Signed == live.Signed{}
	return l.write(ctx, func(w *writer) {
		w.once("an order", "live_intents", "account_id, client_order_id, mode, purpose, boundary, attempt, position, buy, size, price, reduce_only, key_index, nonce, tx_hash, expires_at, created_at",
			account, i.ClientOrderID, mode, string(i.Purpose), orNull(i.Boundary), i.Attempt, i.Position,
			i.Order.Buy, i.Order.Size, i.Order.Price, i.Order.ReduceOnly,
			unless(unsigned, int16(i.Signed.Key)), unless(unsigned, i.Signed.Nonce), unless(unsigned, i.Signed.Hash), orNull(i.Signed.Expires), i.CreatedAt)
	})
}

// Settle stores what became of an order, all of it or nothing: an outcome
// without its fills would hide that the position has changed.
func (l *Live) Settle(ctx context.Context, account string, clientOrderID int64, outcome live.Outcome, at time.Time, fills []live.Fill) error {
	return l.write(ctx, func(w *writer) {
		if w.exec("an outcome", "UPDATE live_intents SET outcome = $3, settled_at = $4 WHERE account_id = $1 AND client_order_id = $2 AND outcome IS NULL",
			account, clientOrderID, string(outcome), at) == 0 {
			w.want("the outcome", int64(1), "SELECT count(*) FROM live_intents WHERE account_id = $1 AND client_order_id = $2 AND outcome = $3 AND settled_at = $4",
				account, clientOrderID, string(outcome), at)
		}
		for _, f := range fills {
			w.once("a fill", "live_fills", "account_id, trade_id, client_order_id, at, size, price, fee",
				account, f.TradeID, clientOrderID, f.At, f.Size, f.Price, f.Fee)
		}
		w.want("the fills", int64(len(fills)), "SELECT count(*) FROM live_fills WHERE account_id = $1 AND client_order_id = $2", account, clientOrderID)
	})
}

// Equity stores what the account was worth at a moment. A second value for
// the same moment is dropped.
func (l *Live) Equity(ctx context.Context, account string, at time.Time, equity float64, position int64) error {
	return l.write(ctx, func(w *writer) {
		w.exec("the equity", "INSERT INTO live_equity (account_id, at, equity, position) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING",
			account, at, equity, position)
	})
}

// Progress loads how far the account has come.
func (l *Live) Progress(ctx context.Context, account string) (live.Progress, error) {
	var p live.Progress
	var err error
	if p.Last, p.Attempts, err = l.last(ctx, account); err != nil {
		return live.Progress{}, fmt.Errorf("store: loading the last decision: %w", err)
	}
	if p.Open, err = l.open(ctx, account); err != nil {
		return live.Progress{}, fmt.Errorf("store: loading the open order: %w", err)
	}
	rows, err := l.conn.Query(ctx, `
		SELECT i.buy, f.trade_id, f.at, f.size, f.price, f.fee
		FROM live_fills f JOIN live_intents i USING (account_id, client_order_id)
		WHERE account_id = $1 ORDER BY f.at, f.trade_id`, account)
	if err == nil {
		p.Trades, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (live.Trade, error) {
			var t live.Trade
			err := row.Scan(&t.Buy, &t.TradeID, &t.At, &t.Size, &t.Price, &t.Fee)
			t.At = t.At.UTC()
			return t, err
		})
	}
	if err != nil {
		return live.Progress{}, fmt.Errorf("store: loading the fills: %w", err)
	}
	return p, nil
}

// last loads the newest boundary and how many orders it has led to.
func (l *Live) last(ctx context.Context, account string) (live.Record, int, error) {
	var boundary, at time.Time
	var direction *int
	var reason, targetReason *string
	var closed, price, equity *float64
	var target *int64
	var attempts int
	err := l.conn.QueryRow(ctx, `
		SELECT boundary, direction, reason, settled_close, price, decided_at, equity, target, target_reason,
		       (SELECT count(*) FROM live_intents i WHERE i.account_id = d.account_id AND i.boundary = d.boundary)
		FROM live_decisions d WHERE account_id = $1 ORDER BY boundary DESC LIMIT 1`, account).
		Scan(&boundary, &direction, &reason, &closed, &price, &at, &equity, &target, &targetReason, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return live.Record{}, 0, nil
	} else if err != nil {
		return live.Record{}, 0, err
	}
	r := live.Record{Decision: paper.Decision{Boundary: boundary.UTC(), Reason: value(reason), Direction: value(direction),
		Close: value(closed), Price: value(price), At: at.UTC()}}
	if target != nil {
		r.Sized, r.Target, r.TargetReason, r.Equity = true, *target, live.Reason(value(targetReason)), value(equity)
	}
	return r, attempts, nil
}

// open loads the order without an outcome, or nil. The schema allows only one.
func (l *Live) open(ctx context.Context, account string) (*live.Intent, error) {
	var i live.Intent
	var boundary, expires *time.Time
	var key *uint8
	var nonce *int64
	var hash *string
	err := l.conn.QueryRow(ctx, `
		SELECT client_order_id, purpose, boundary, attempt, position, buy, size, price, reduce_only, key_index, nonce, tx_hash, expires_at, created_at
		FROM live_intents WHERE account_id = $1 AND outcome IS NULL`, account).
		Scan(&i.ClientOrderID, &i.Purpose, &boundary, &i.Attempt, &i.Position, &i.Order.Buy, &i.Order.Size, &i.Order.Price, &i.Order.ReduceOnly,
			&key, &nonce, &hash, &expires, &i.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	i.Boundary, i.CreatedAt = value(boundary).UTC(), i.CreatedAt.UTC()
	i.Signed = live.Signed{Key: value(key), Nonce: value(nonce), Hash: value(hash), Expires: value(expires).UTC()}
	return &i, nil
}

// value turns NULL into the zero value.
func value[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// once inserts a row. If the table refuses it for a row that is there
// already, that row must be the same one.
func (w *writer) once(what, table, columns string, args ...any) {
	names := strings.Split(columns, ", ")
	values, same := make([]string, len(names)), make([]string, len(names))
	for i, name := range names {
		values[i] = fmt.Sprintf("$%d", i+1)
		same[i] = fmt.Sprintf("%s IS NOT DISTINCT FROM $%d", name, i+1)
	}
	if w.exec(what, "INSERT INTO "+table+" ("+columns+") VALUES ("+strings.Join(values, ", ")+") ON CONFLICT DO NOTHING", args...) == 0 {
		w.want(what, 1, "SELECT count(*) FROM "+table+" WHERE "+strings.Join(same, " AND "), args...)
	}
}

// want fails with ErrConflict unless the query counts n rows.
func (w *writer) want(what string, n int64, sql string, args ...any) {
	if w.err != nil {
		return
	}
	var found int64
	if err := w.tx.QueryRow(w.ctx, sql, args...).Scan(&found); err != nil {
		w.err = fmt.Errorf("store: looking for %s: %w", what, err)
	} else if found != n {
		w.err = fmt.Errorf("store: writing %s: %w", what, ErrConflict)
	}
}
