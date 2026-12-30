package trader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/candles"
	"github.com/jareeee/lighter-perpetual-bot/internal/evaluate"
	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/runner"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
)

// maxOrders is how many orders one boundary may lead to: two for a flip, and
// five more for what is left unfilled.
const maxOrders = 7

// Ledger is where everything is stored. An error means that it cannot be.
type Ledger interface {
	Decide(ctx context.Context, d paper.Decision) error
	SetTarget(ctx context.Context, boundary time.Time, target int64, reason live.Reason, equity float64) error
	Intend(ctx context.Context, i live.Intent) error
	Settle(ctx context.Context, clientOrderID int64, r Result) error
	Equity(ctx context.Context, a Account) error
}

// Trader has what a step needs.
type Trader struct {
	// Decide works out the decision at a boundary, as runner.Runner does.
	Decide    func(ctx context.Context, boundary time.Time) (paper.Decision, error)
	StartHour int // of the strategy's candles, in UTC
	Limits    live.Limits
	Slippage  float64
	Market    lighter.Specs
	Venue     Venue
	Ledger    Ledger
	Clock     settle.Clock
	Limit     time.Duration // how long after a boundary it may decide and trade
	Retry     time.Duration // between two tries to read
	Log       io.Writer     // never a prediction or a direction
}

// Step does what is due at now, for an account created at created that has
// come as far as p. It settles an order that was left open, records the
// boundaries that were missed, and trades the newest one if there is still
// time. Taking a step again, with what is stored by then, goes on where the
// one before it stopped.
func (t Trader) Step(ctx context.Context, now, created time.Time, p live.Progress) error {
	// What the account shows must be from after all of this.
	after := p.Last.At
	if n := len(p.Trades); n > 0 {
		after = later(after, p.Trades[n-1].At)
	}
	if i := p.Open; i != nil {
		r, err := t.Venue.Recover(ctx, *i)
		if err != nil {
			return fmt.Errorf("trader: the order that was left open: %w", err)
		}
		if err := t.settle(ctx, *i, r); err != nil {
			return err
		}
		after = later(after, r.At)
	}
	newest := candles.WindowOpen(now, t.StartHour)
	inTime := !now.After(newest.Add(t.Limit))
	if p.Last.Boundary.Equal(newest) {
		if !inTime {
			return nil
		}
		return t.trade(ctx, p.Last, p.Attempts, after)
	}
	from := p.Last.Boundary
	if from.IsZero() {
		from = created
	}
	for b := candles.WindowOpen(from, t.StartHour).Add(evaluate.Interval); !b.After(newest); b = b.Add(evaluate.Interval) {
		if b.Equal(newest) && inTime {
			break
		}
		t.logf("%s: missed", b.Format(time.RFC3339))
		if err := t.Ledger.Decide(ctx, paper.Decision{Boundary: b, Reason: runner.ReasonMissed, At: t.now()}); err != nil {
			return err
		}
	}
	if !inTime {
		return nil
	}
	d, err := t.Decide(ctx, newest)
	if err != nil {
		return err
	}
	if d.Reason != "" {
		d.At = t.now()
	}
	if err := t.Ledger.Decide(ctx, d); err != nil {
		return err
	}
	return t.trade(ctx, live.Record{Decision: d}, 0, later(after, d.At))
}

// trade sends orders until the account has the position that the decision
// asks for, or until no more may be sent. orders is how many the boundary
// has led to already.
func (t Trader) trade(ctx context.Context, r live.Record, orders int, after time.Time) error {
	if r.Reason != "" {
		return nil // the position stays as it is
	}
	name := r.Boundary.Format(time.RFC3339)
	deadline := r.Boundary.Add(t.Limit)
	for {
		a, err := read(ctx, t, deadline, after, t.Venue.Account)
		if err != nil {
			return fmt.Errorf("trader: %s: account: %w", name, err)
		}
		// An open position keeps its target while it is filled. A flat
		// account that should not be is at the start, or at a flip whose
		// close has changed the equity. A target of 0 stays: after a close
		// for the lowest equity, a good fill must not open again.
		if !r.Sized || a.Position == 0 && r.Target != 0 {
			r.Target, r.TargetReason, err = live.Target(t.Limits, t.Market, r.Direction, a.Equity, r.Price)
			if err != nil {
				return err
			}
			r.Sized, r.Equity = true, a.Equity
			if err := t.Ledger.SetTarget(ctx, r.Boundary, r.Target, r.TargetReason, r.Equity); err != nil {
				return err
			}
		}
		if a.Position == r.Target {
			return t.done(ctx, r, a, live.ReasonOnTarget)
		}
		book, err := read(ctx, t, deadline, after, t.Venue.Book)
		if err != nil {
			return fmt.Errorf("trader: %s: order book: %w", name, err)
		}
		o, reason, err := live.Next(r.Target, a.Position, quote(book), t.Slippage, t.Market)
		if err != nil {
			return err
		}
		if reason == live.ReasonNoQuote {
			after = book.At
			continue
		}
		if reason == "" && orders >= maxOrders {
			reason = "too many orders"
		} else if reason == "" && t.Clock.Now().After(deadline) {
			reason = "too late"
		}
		if reason != "" {
			return t.done(ctx, r, a, reason)
		}
		orders++
		i := live.Intent{ClientOrderID: clientOrderID(r.Boundary, orders), Purpose: live.PurposeBoundary, Boundary: r.Boundary,
			Attempt: orders, Position: a.Position, Order: o, CreatedAt: t.now()}
		if i, err = t.Venue.Sign(i); err != nil {
			return fmt.Errorf("trader: %s: order %d: %w", name, orders, err)
		}
		if err := t.Ledger.Intend(ctx, i); err != nil {
			return err
		}
		res, err := t.Venue.Place(ctx, i)
		if err != nil {
			return fmt.Errorf("trader: %s: order %d: %w", name, orders, err)
		}
		if err := t.settle(ctx, i, res); err != nil {
			return err
		}
		after = res.At
	}
}

// done stores what the account is worth at the end of a boundary.
func (t Trader) done(ctx context.Context, r live.Record, a Account, reason live.Reason) error {
	left := r.Target - a.Position
	t.logf("%s: %s, %d steps from the target %s", r.Boundary.Format(time.RFC3339), reason, max(left, -left), r.TargetReason)
	return t.Ledger.Equity(ctx, a)
}

func (t Trader) settle(ctx context.Context, i live.Intent, r Result) error {
	var filled int64
	for _, f := range r.Fills {
		filled += f.Size
	}
	t.logf("order %d: %s, filled %d of %d steps", i.ClientOrderID, r.Outcome, filled, i.Order.Size)
	return t.Ledger.Settle(ctx, i.ClientOrderID, r)
}

// clientOrderID names the nth order of a boundary.
func clientOrderID(boundary time.Time, n int) int64 {
	return boundary.Unix()*100 + int64(n)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func quote(b lighter.Book) live.Quote {
	var q live.Quote
	if len(b.Asks) > 0 {
		q.Ask = b.Asks[0].Price
	}
	if len(b.Bids) > 0 {
		q.Bid = b.Bids[0].Price
	}
	return q
}

// read calls get until it succeeds or the deadline passes. Its error is a
// context error only if ctx itself ended.
func read[T any](ctx context.Context, t Trader, deadline, after time.Time, get func(context.Context, time.Time) (T, error)) (T, error) {
	var zero T
	last := errors.New("no try")
	for !t.Clock.Now().After(deadline) {
		limited, cancel := context.WithTimeout(ctx, deadline.Sub(t.Clock.Now()))
		v, err := get(limited, after)
		cancel()
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if err == nil {
			return v, nil
		}
		if errors.Is(err, ErrForeign) {
			return zero, err // it has waited long enough already
		}
		last = err
		pause := t.Retry
		if errors.Is(err, lighter.ErrStale) {
			pause = time.Second // a cached response is soon replaced
		}
		t.logf("read failed: %v", err)
		if err := t.Clock.WaitUntil(ctx, t.Clock.Now().Add(pause)); err != nil {
			return zero, err
		}
	}
	return zero, fmt.Errorf("the limit passed; the last read failed: %s", last.Error())
}

// now is this computer's time, as Postgres can keep it.
func (t Trader) now() time.Time { return t.Clock.Now().UTC().Truncate(time.Microsecond) }

func (t Trader) logf(format string, args ...any) {
	fmt.Fprintf(t.Log, format+"\n", args...)
}
