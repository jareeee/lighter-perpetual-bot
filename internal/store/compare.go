package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Reader is a connection that cannot write.
type Reader struct {
	conn *pgx.Conn
}

// OpenReader connects without migrating. A command that only looks must not
// bring the database to a version that a running bot from an older binary
// does not know: it could not connect again.
func OpenReader(ctx context.Context, url string) (*Reader, error) {
	conn, err := dial(ctx, url, map[string]string{"default_transaction_read_only": "on"})
	if err != nil {
		return nil, err
	}
	return &Reader{conn: conn}, nil
}

// Close closes the connection.
func (r *Reader) Close(ctx context.Context) error {
	return r.conn.Close(ctx)
}

// Pairs loads the boundaries since both accounts have decisions, oldest
// first, with the decimals of the market. It needs no lock, so both may be
// running.
func (r *Reader) Pairs(ctx context.Context, paperAccount, account string) (pairs []live.Pair, sizeDecimals, priceDecimals int, err error) {
	err = r.conn.QueryRow(ctx, `SELECT size_decimals, price_decimals FROM live_accounts WHERE id = $1`, account).Scan(&sizeDecimals, &priceDecimals)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, 0, fmt.Errorf("store: there is no account %q", account)
	} else if err != nil {
		return nil, 0, 0, fmt.Errorf("store: loading the account: %w", err)
	}
	rows, err := r.conn.Query(ctx, `
		SELECT boundary, p.strategy_sha256 <> l.strategy_sha256,
		       p.decided_at, p.direction, p.reason, p.settled_close, p.fill_price,
		       l.decided_at, l.direction, l.reason, l.settled_close, l.price
		FROM (SELECT * FROM decisions WHERE account_id = $1) p
		FULL JOIN (SELECT * FROM live_decisions WHERE account_id = $2) l USING (boundary)
		WHERE boundary >= (SELECT min(boundary) FROM decisions WHERE account_id = $1)
		  AND boundary >= (SELECT min(boundary) FROM live_decisions WHERE account_id = $2)
		ORDER BY boundary`, paperAccount, account)
	if err == nil {
		pairs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (live.Pair, error) {
			var p live.Pair
			var other *bool
			var onPaper, onLive side
			err := row.Scan(&p.Boundary, &other, &onPaper.at, &onPaper.direction, &onPaper.reason, &onPaper.closed, &onPaper.price,
				&onLive.at, &onLive.direction, &onLive.reason, &onLive.closed, &onLive.price)
			p.Boundary, p.OtherStrategy = p.Boundary.UTC(), value(other)
			p.Paper, p.Live = onPaper.decision(p.Boundary), onLive.decision(p.Boundary)
			return p, err
		})
	}
	if err != nil {
		return nil, 0, 0, fmt.Errorf("store: loading the decisions: %w", err)
	}

	index := make(map[time.Time]int, len(pairs))
	for i, p := range pairs {
		index[p.Boundary] = i
	}
	rows, err = r.conn.Query(ctx, `
		SELECT i.boundary, i.buy, f.trade_id, f.at, f.size, f.price, f.fee
		FROM live_fills f JOIN live_intents i USING (account_id, client_order_id)
		WHERE account_id = $1 AND i.boundary IS NOT NULL ORDER BY f.at, f.trade_id`, account)
	if err == nil {
		var boundary time.Time
		var t live.Trade
		_, err = pgx.ForEachRow(rows, []any{&boundary, &t.Buy, &t.TradeID, &t.At, &t.Size, &t.Price, &t.Fee}, func() error {
			if i, ok := index[boundary.UTC()]; ok {
				t.At = t.At.UTC()
				pairs[i].Trades = append(pairs[i].Trades, t)
			}
			return nil
		})
	}
	if err != nil {
		return nil, 0, 0, fmt.Errorf("store: loading the fills: %w", err)
	}
	return pairs, sizeDecimals, priceDecimals, nil
}

// side is one account's half of a row, all NULL if it has no decision.
type side struct {
	at            *time.Time
	direction     *int
	reason        *string
	closed, price *float64
}

func (s side) decision(boundary time.Time) *paper.Decision {
	if s.at == nil {
		return nil
	}
	return &paper.Decision{Boundary: boundary, Reason: value(s.reason), Direction: value(s.direction),
		Close: value(s.closed), Price: value(s.price), At: s.at.UTC()}
}
