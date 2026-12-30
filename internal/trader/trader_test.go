package trader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

var errCut = errors.New("the process ends here")

// world is a market with a clock, and a ledger in memory that keeps what the
// real one keeps. It can end the process before or after any write.
type world struct {
	t         *testing.T
	now       time.Time
	direction int
	reason    string
	depth     float64 // the size at each of the book's prices
	books     int     // how many were read
	marks     int
	markPrice float64 // the one that comes with the decision
	noAsks    int     // for how many books
	offline   func(time.Time) bool

	created  time.Time
	progress live.Progress
	log      []string
	cut      string           // the write to end at, such as "after order 1"
	signed   map[string]*sent // by hash, for the live venue
}

func (w *world) Now() time.Time { return w.now }

func (w *world) WaitUntil(ctx context.Context, t time.Time) error {
	if w.cut == "waiting for an order" && w.progress.Open != nil {
		return errCut
	}
	if t.After(w.now) {
		w.now = t
	}
	return ctx.Err()
}

// book has a price of 100 and two more on each side, a tick apart.
func (w *world) book(_ context.Context, after time.Time) (lighter.Book, error) {
	w.now = w.now.Add(time.Second)
	if w.offline != nil && w.offline(w.now) {
		return lighter.Book{}, errors.New("offline")
	}
	if !w.now.After(after) {
		return lighter.Book{}, lighter.ErrStale
	}
	w.books++
	b := lighter.Book{At: w.now}
	for i := range 3 {
		b.Asks = append(b.Asks, lighter.Level{Price: 100 + float64(i)/10, Size: w.depth})
		b.Bids = append(b.Bids, lighter.Level{Price: 99.9 - float64(i)/10, Size: w.depth})
	}
	if w.books <= w.noAsks {
		b.Asks = nil
	}
	return b, nil
}

func (w *world) mark(context.Context, time.Time) (paper.Mark, error) {
	w.marks++
	return paper.Mark{Price: 100, At: w.now}, nil
}

func (w *world) write(what string, do func()) error {
	if w.cut == "before "+what {
		return errCut
	}
	do()
	w.log = append(w.log, what)
	if w.cut == "after "+what {
		return errCut
	}
	return nil
}

func (w *world) Decide(_ context.Context, d paper.Decision) error {
	if !d.Boundary.After(w.progress.Last.Boundary) || d.At.IsZero() {
		w.t.Errorf("decision %+v after the one of %v", d, w.progress.Last.Boundary)
	}
	what := fmt.Sprintf("decision %s%s", d.Boundary.Format("02T15"), strings.TrimSuffix(" "+d.Reason, " "))
	return w.write(what, func() { w.progress.Last, w.progress.Attempts = live.Record{Decision: d}, 0 })
}

func (w *world) SetTarget(_ context.Context, b time.Time, target int64, reason live.Reason, equity float64) error {
	if last := &w.progress.Last; !last.Boundary.Equal(b) {
		w.t.Errorf("target for %v, the last decision is of %v", b, last.Boundary)
	}
	return w.write(strings.TrimSuffix(fmt.Sprintf("target %d %s", target, reason), " "), func() {
		last := &w.progress.Last
		last.Sized, last.Target, last.TargetReason, last.Equity = true, target, reason, equity
	})
}

func (w *world) Intend(_ context.Context, i live.Intent) error {
	if w.progress.Open != nil || i.Attempt != w.progress.Attempts+1 {
		w.t.Errorf("order %+v while %+v is open, after %d", i, w.progress.Open, w.progress.Attempts)
	}
	return w.write(fmt.Sprintf("order %d", i.Attempt), func() { w.progress.Open, w.progress.Attempts = &i, i.Attempt })
}

func (w *world) Settle(_ context.Context, id int64, r Result) error {
	open := w.progress.Open
	if open == nil || open.ClientOrderID != id {
		w.t.Fatalf("result of order %d while %+v is open", id, open)
	}
	var filled int64
	for _, f := range r.Fills {
		filled += f.Size
	}
	return w.write(fmt.Sprintf("%s %d", r.Outcome, filled), func() {
		w.progress.Open = nil
		for _, f := range r.Fills {
			w.progress.Trades = append(w.progress.Trades, live.Trade{Buy: open.Order.Buy, Fill: f})
		}
	})
}

func (w *world) Equity(_ context.Context, a Account) error {
	return w.write(fmt.Sprintf("equity %.2f at %d", a.Equity, a.Position), func() {})
}

// step runs one step like a process that has just started: all it knows is
// what is stored. It returns what the step stored.
func (w *world) step() (string, error) {
	shadow := NewShadow(market, 1000, slices.Clone(w.progress.Trades), w.book, w.mark)
	t := Trader{
		Decide: func(_ context.Context, b time.Time) (paper.Decision, error) {
			w.now = w.now.Add(10 * time.Second)
			if w.reason != "" {
				return paper.Decision{Boundary: b, Reason: w.reason}, nil
			}
			shadow.Mark = paper.Mark{Price: w.markPrice, At: w.now}
			return paper.Decision{Boundary: b, Direction: w.direction, Close: 99, Price: 100, At: w.now}, nil
		},
		StartHour: 4, Limits: live.Limits{Leverage: 2, MarginFraction: 0.5, MaxPosition: 5000, MinEquity: 100}, Slippage: 0.01,
		Market: market, Venue: shadow, Ledger: w, Clock: w, Limit: 15 * time.Minute, Retry: 5 * time.Second, Log: io.Discard,
	}
	w.log = nil
	p := w.progress
	p.Trades = slices.Clone(p.Trades)
	err := t.Step(w.t.Context(), w.now, w.created, p)
	return strings.Join(w.log, ", "), err
}

func newWorld(t *testing.T, direction int) *world {
	return &world{t: t, now: b0, created: b0.Add(-time.Hour), direction: direction, depth: 1000, markPrice: 100}
}

// check takes a step at a boundary n intervals after b0.
func (w *world) check(n int, want string) {
	w.t.Helper()
	w.now = b0.Add(time.Duration(n) * 12 * time.Hour)
	if got, err := w.step(); err != nil || got != want {
		w.t.Errorf("step %d stored\n%s, %v; want\n%s", n, got, err, want)
	}
}

func TestStep(t *testing.T) {
	w := newWorld(t, 1)
	// 1000 * 0.5 * 2 / 100 = 10. It buys at 100, and the middle is 99.95.
	w.check(0, "decision 02T04, target 1000, order 1, executed 1000, equity 999.50 at 1000")
	w.check(1, "decision 02T16, target 1000, equity 1000.00 at 1000") // at the mark of the decision
	w.direction = -1                                                  // sells at 99.9: 1000 - 10 * 0.1 = 999
	w.check(2, "decision 03T04, target -1000, order 1, executed 1000, target -999, order 2, executed 999, equity 998.50 at -999")
	w.reason = "gap"
	w.check(3, "decision 03T16 gap")
	w.reason, w.direction = "", 0
	w.check(4, "decision 04T04, target 0, order 1, executed 999, equity 998.00 at 0")
	w.check(7, "decision 04T16 missed, decision 05T04 missed, decision 05T16, target 0, equity 998.00 at 0")
	if w.marks != 0 {
		t.Errorf("%d reads of the mark, want none: the decision brings one", w.marks)
	}
}

func TestStepBetweenBoundaries(t *testing.T) {
	for name, tt := range map[string]struct {
		now, created time.Time
		want         string
	}{
		"new, too late":              {b0.Add(16 * time.Minute), b0.Add(16 * time.Minute), ""},
		"new, in time":               {b0.Add(14 * time.Minute), b0.Add(14 * time.Minute), "decision 02T04, target 1000, order 1, executed 1000, equity 999.50 at 1000"},
		"started before, slept over": {b0.Add(16 * time.Minute), b0.Add(-time.Hour), "decision 02T04 missed"},
	} {
		w := newWorld(t, 1)
		w.now, w.created = tt.now, tt.created
		if got, err := w.step(); err != nil || got != tt.want {
			t.Errorf("%s: %s, %v; want %s", name, got, err, tt.want)
		}
	}
}

// What a thin book leaves unfilled is tried again on a newer book.
func TestStepFillsInParts(t *testing.T) {
	w := newWorld(t, 1)
	// Three prices are within the limit, so 4.5 an order. The first two cost
	// 1.5 * (0.1 + 0.2) more than at 100, and the middle is 0.05 below it.
	w.depth = 1.5
	w.check(0, "decision 02T04, target 1000, order 1, executed 450, order 2, executed 450, order 3, executed 100, equity 998.60 at 1000")
	if w.books != 3 {
		t.Errorf("%d books, want one for each order", w.books)
	}
	w = newWorld(t, 1)
	w.depth = 0.4
	w.check(0, "decision 02T04, target 1000, order 1, executed 120, order 2, executed 120, order 3, executed 120, order 4, executed 120, "+
		"order 5, executed 120, order 6, executed 120, order 7, executed 120, equity 998.74 at 840")
	w = newWorld(t, 1)
	w.noAsks = 2
	w.check(0, "decision 02T04, target 1000, target 1000, target 1000, order 1, executed 1000, equity 999.50 at 1000")
}

// A close for the lowest equity must be the end of it, even if it fills so
// well that the equity is above the limit again.
func TestStepStaysClosed(t *testing.T) {
	w := newWorld(t, 1)
	w.check(0, "decision 02T04, target 1000, order 1, executed 1000, equity 999.50 at 1000")
	w.markPrice = 10 // 1000 - 10 * 90 = 100, the lowest equity
	w.check(1, "decision 02T16, target 0 low_equity, order 1, executed 1000, equity 999.00 at 0")
}

func TestStepStopsAtTheLimit(t *testing.T) {
	w := newWorld(t, 1)
	w.offline = func(at time.Time) bool { return at.After(b0) }
	got, err := w.step()
	if err == nil || got != "decision 02T04, target 1000" {
		t.Errorf("stored %s, %v; want no order and an error", got, err)
	}
	if late := w.now.Sub(b0); late < 15*time.Minute || late > 16*time.Minute {
		t.Errorf("gave up after %v, want about 15m", late)
	}
	// The book comes back just before the limit, and the answer after it.
	w = newWorld(t, 1)
	w.offline = func(at time.Time) bool { w.now = b0.Add(15*time.Minute + time.Second); return false }
	if got, err := w.step(); err != nil || got != "decision 02T04, target 1000, equity 1000.00 at 0" {
		t.Errorf("stored %s, %v; want no order after the limit", got, err)
	}
}

// Ending the process at any write and starting again leads to the same
// position, and never to a decision or a fill twice.
func TestStepAfterACrash(t *testing.T) {
	flip := func() *world {
		w := newWorld(t, 1)
		w.check(0, "decision 02T04, target 1000, order 1, executed 1000, equity 999.50 at 1000")
		w.now, w.direction = b0.Add(12*time.Hour), -1
		return w
	}
	w := flip()
	if _, err := w.step(); err != nil {
		t.Fatal(err)
	}
	writes, trades := slices.Clone(w.log), len(w.progress.Trades)
	if len(writes) != 8 {
		t.Fatalf("a flip stores %q", writes)
	}
	for _, what := range writes {
		for _, when := range []string{"before ", "after "} {
			w := flip()
			w.cut = when + what
			if got, err := w.step(); !errors.Is(err, errCut) {
				t.Fatalf("%s: stored %s, %v", w.cut, got, err)
			}
			cut := w.cut
			w.cut = ""
			got, err := w.step()
			var position int64
			for _, trade := range w.progress.Trades {
				if trade.Buy {
					position += trade.Size
				} else {
					position -= trade.Size
				}
			}
			if err != nil || position != -999 || len(w.progress.Trades) != trades || w.progress.Open != nil {
				t.Errorf("%s: then stored %s, %v; at %d with %d trades", cut, got, err, position, len(w.progress.Trades))
			}
		}
	}
}

// A position whose target was not stored is valued at a new mark price.
func TestStepReadsTheMark(t *testing.T) {
	w := newWorld(t, 1)
	w.check(0, "decision 02T04, target 1000, order 1, executed 1000, equity 999.50 at 1000")
	w.now, w.cut = b0.Add(12*time.Hour), "after decision 02T16"
	if _, err := w.step(); !errors.Is(err, errCut) {
		t.Fatal(err)
	}
	w.cut, w.now = "", w.now.Add(time.Minute)
	if got, err := w.step(); err != nil || got != "target 1000, equity 1000.00 at 1000" || w.marks != 1 {
		t.Errorf("stored %s, %v, with %d reads of the mark", got, err, w.marks)
	}
}
