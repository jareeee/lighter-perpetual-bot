package store

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

var (
	sha   = strings.Repeat("0", 64)
	rules = paper.Rules{Leverage: 3, MarginFraction: 0.9, FeeRate: 0.0007, Market: lighter.Specs{
		MinInitialMargin: 0.1, MaintenanceMargin: 0.05, LiquidationFee: 0.01, SizeDecimals: 4, MinBase: 0.001, MinQuote: 1}}
)

// step collects what the engine does in one step.
type step struct {
	t      *testing.T
	state  paper.State
	events []paper.Events
}

func (s *step) add(next paper.State, ev paper.Events, err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
	s.state, s.events = next, append(s.events, ev)
}

// advance goes n hours on, with trades up to high, to a mark of 101.3.
func (s *step) advance(n int, high float64) {
	s.t.Helper()
	var hours []paper.Hour
	end := s.state.CheckedTo
	for i := range n {
		at := end
		end = end.Add(time.Hour)
		hours = append(hours, paper.Hour{Start: at, Low: 99, High: high, Funding: lighter.Funding{Time: end, LongPays: 0.013 * float64(i%3-1)}})
	}
	s.add(s.state.Advance(rules, hours, paper.Mark{Price: 101.3, At: end.Add(20 * time.Second)}))
}

func (s *step) decide(direction int, price float64) {
	s.t.Helper()
	b := s.state.CheckedTo
	s.add(s.state.Decide(rules, paper.Decision{Boundary: b, Direction: direction, Close: price - 0.1, Price: price, At: b.Add(25 * time.Second)}))
}

func (s *step) miss(boundary time.Time) {
	s.t.Helper()
	s.add(s.state.Decide(rules, paper.Decision{Boundary: boundary, Reason: "late"}))
}

// rows reads whole rows into structs with the same fields.
func rows[T any](t *testing.T, conn *pgx.Conn, sql string) []T {
	t.Helper()
	conn.TypeMap().RegisterType(&pgtype.Type{Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC}})
	r, err := conn.Query(t.Context(), sql)
	if err != nil {
		t.Fatal(err)
	}
	all, err := pgx.CollectRows(r, pgx.RowToStructByPos[T])
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// stored is everything in the event tables, as the engine's own events.
func stored(t *testing.T, conn *pgx.Conn) paper.Events {
	t.Helper()
	return paper.Events{
		Fundings: rows[paper.FundingEvent](t, conn, "SELECT at, opened_at, long_pays, payment, wallet FROM funding_events ORDER BY at"),
		Fills:    rows[paper.Fill](t, conn, "SELECT action, at, opened_at, direction, quantity, price, pnl, fee, wallet FROM fills ORDER BY at, action"),
	}
}

const (
	decisions  = "SELECT boundary, coalesce(reason, ''), coalesce(direction, 0), coalesce(settled_close, 0), coalesce(fill_price, 0), CASE WHEN reason IS NULL THEN decided_at ELSE boundary END FROM decisions ORDER BY 1"
	valuations = "SELECT mark, at, wallet, unrealized FROM equity_snapshots WHERE reason = 'check' ORDER BY at"
	closed     = "SELECT count(*) || ' ' || count(*) FILTER (WHERE close_action = 'liquidation') FROM positions WHERE closed_at IS NOT NULL"
)

// dump is the whole database, to see that nothing changed.
func dump(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	var all strings.Builder
	for _, table := range []string{"accounts", "positions", "fills", "funding_events", "decisions", "equity_snapshots"} {
		all.WriteString(query(t, conn, "SELECT coalesce(string_agg(x::text, E'\\n' ORDER BY x::text), '') FROM "+table+" x") + "\n")
	}
	return all.String()
}

func TestWrite(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	s, conn := open(t, url), connect(t, url)
	state, err := s.Account(t.Context(), "a", 3, math.Nextafter(1000.1, 2000), start)
	if err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	var all paper.Events
	var wantDecisions []paper.Decision
	var wantValuations []paper.Valuation
	for _, tt := range []struct {
		name   string
		run    func(*step)
		closed string // positions, and how many of them by a liquidation
	}{
		{"open", func(p *step) { p.decide(1, 100.7) }, "0 0"},
		{"funding", func(p *step) { p.advance(5, 102) }, "0 0"},
		{"the same price again", func(p *step) { p.advance(0, 0) }, "0 0"},
		{"flip", func(p *step) { p.advance(7, 102); p.decide(-1, 101.1) }, "1 0"},
		{"no decision", func(p *step) { p.miss(start.Add(day)) }, "1 0"},
		{"after a long stop", func(p *step) {
			p.miss(start.Add(day * 3 / 2))
			p.miss(start.Add(day * 2))
			p.advance(48, 102)
			p.decide(-1, 100.3)
		}, "2 0"},
		{"liquidation", func(p *step) { p.advance(3, 200) }, "3 1"},
		{"flat", func(p *step) { p.advance(9, 102); p.decide(0, 100) }, "3 1"},
	} {
		p := step{t: t, state: state}
		tt.run(&p)
		for _, ev := range p.events {
			all.Fundings, all.Fills = append(all.Fundings, ev.Fundings...), append(all.Fills, ev.Fills...)
			if d := ev.Decision; d != nil {
				if d.Reason != "" {
					d.At = d.Boundary // as the query gives it
				}
				wantDecisions = append(wantDecisions, *d)
			}
			if v := ev.Valuation; v != nil && (len(wantValuations) == 0 || wantValuations[len(wantValuations)-1] != *v) {
				wantValuations = append(wantValuations, *v)
			}
		}
		var first string
		for _, time := range []string{"once", "twice"} {
			if err := s.Write(t.Context(), "a", sha, state, p.state, p.events); err != nil {
				t.Fatalf("%s, %s: %v", tt.name, time, err)
			}
			if got, err := s.Account(t.Context(), "a", 3, 1, start); err != nil || got != p.state {
				t.Errorf("%s, %s: account = %+v, %v; want %+v", tt.name, time, got, err, p.state)
			}
			now := dump(t, conn)
			if first == "" {
				first = now
			} else if now != first {
				t.Errorf("%s: writing it twice changed the database", tt.name)
			}
		}
		if got := query(t, conn, closed); got != tt.closed {
			t.Errorf("%s: closed positions = %s, want %s", tt.name, got, tt.closed)
		}
		state = p.state
	}
	// A close and an open can share their time; the query puts the close first.
	if got := stored(t, conn); !slices.Equal(got.Fills, all.Fills) || !slices.Equal(got.Fundings, all.Fundings) {
		t.Errorf("stored %+v\nwant %+v", got, all)
	}
	if got := rows[paper.Decision](t, conn, decisions); !slices.Equal(got, wantDecisions) {
		t.Errorf("decisions = %+v\nwant %+v", got, wantDecisions)
	}
	if got := rows[paper.Valuation](t, conn, valuations); !slices.Equal(got, wantValuations) {
		t.Errorf("valuations = %+v\nwant %+v", got, wantValuations)
	}
}

func TestWriteRefuses(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	s, conn := open(t, url), connect(t, url)
	before, err := s.Account(t.Context(), "a", 3, 1000, start)
	if err != nil {
		t.Fatal(err)
	}
	first := step{t: t, state: before}
	first.decide(1, 100)
	if err := s.Write(t.Context(), "a", sha, before, first.state, first.events); err != nil {
		t.Fatal(err)
	}
	want := dump(t, conn)
	tests := []struct {
		name     string
		before   paper.State
		change   func(*step) // after a good step of an hour and a flip
		conflict bool
	}{
		{"stale", before, func(*step) {}, true},
		{"stale, to the stored state", before, func(p *step) { p.state = first.state }, true},
		{"stale, with the stored events", before, func(p *step) { p.events = first.events }, true},
		{"another wallet", func() paper.State { b := first.state; b.Wallet++; return b }(), func(*step) {}, true},
		{"another hour", func() paper.State { b := first.state; b.CheckedTo = b.CheckedTo.Add(time.Hour); return b }(), func(*step) {}, true},
		{"the last event is bad", first.state, func(p *step) {
			p.events = append(p.events, paper.Events{Valuation: &paper.Valuation{Mark: paper.Mark{Price: 1, At: start}, Wallet: -98765}})
		}, false},
		{"a boundary twice", first.state, func(p *step) { p.events = append(p.events, first.events[0]) }, false},
		{"a close of no position", first.state, func(p *step) { p.events[1].Fills[0].OpenedAt = start }, false},
		{"a liquidation after the close", first.state, func(p *step) {
			again := p.events[1].Fills[0]
			again.Action = paper.Liquidated
			p.events[1].Fills = append(p.events[1].Fills, again)
		}, false},
		{"another position after it", first.state, func(p *step) { p.state.Position.Quantity++ }, false},
		{"half a microsecond", first.state, func(p *step) { p.events[0].Valuation.At = start.Add(500) }, false},
	}
	for _, tt := range tests {
		p := step{t: t, state: first.state}
		p.advance(1, 102)
		p.decide(-1, 101)
		tt.change(&p)
		err := s.Write(t.Context(), "a", sha, tt.before, p.state, p.events)
		if err == nil || errors.Is(err, ErrConflict) != tt.conflict {
			t.Errorf("%s: error = %v, want a conflict: %v", tt.name, err, tt.conflict)
			continue
		}
		var refused *pgconn.PgError
		wallet := fmt.Sprint(p.state.Wallet)
		if errors.As(err, &refused) || strings.Contains(err.Error(), "98765") || strings.Contains(err.Error(), wallet) {
			t.Errorf("%s: error %v shows or wraps the row", tt.name, err)
		}
		if dump(t, conn) != want {
			t.Fatalf("%s: the database changed", tt.name)
		}
	}
}

func TestLock(t *testing.T) {
	t.Parallel()
	url, id := testURL(t), rand.Text() // locks are shared by all schemas
	first, second := open(t, url), open(t, url)
	if err := first.Lock(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := second.Lock(t.Context(), id); !errors.Is(err, ErrLocked) {
		t.Errorf("second lock = %v, want ErrLocked", err)
	}
	if err := second.Lock(t.Context(), id+"b"); err != nil {
		t.Errorf("another account: %v", err)
	}
	if err := first.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Postgres notices the closed connection a moment later.
	err := second.Lock(t.Context(), id)
	for deadline := time.Now().Add(5 * time.Second); errors.Is(err, ErrLocked) && time.Now().Before(deadline); err = second.Lock(t.Context(), id) {
		time.Sleep(time.Millisecond)
	}
	if err != nil {
		t.Errorf("after the first closed: %v", err)
	}
}
