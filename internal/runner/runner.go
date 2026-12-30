// Package runner takes the paper engine through time: it reads what a step
// needs from Lighter and applies it. It writes nothing. A replay runs the
// same code on recorded responses, with a clock that does not wait.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/candles"
	"github.com/jareeee/lighter-perpetual-bot/internal/evaluate"
	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// Windows is how many 12H candles are read at a boundary: one request's
// worth of source candles.
const Windows = 160

// hourDelay is how long after the hour its funding and candle are read.
const hourDelay = 5 * time.Minute

// Why a boundary got no decision, besides the codes of evaluate.InputError.
const (
	ReasonMissed     = "missed"      // the bot was not running
	ReasonNotSettled = "not_settled" // the close did not settle in time
	ReasonNoData     = "no_data"     // Lighter did not give the rest in time
)

// Runner has what a step needs. Use a new Client for every step: the
// requests of a step are then the same when it is replayed.
type Runner struct {
	Client   *lighter.Client
	MarketID int
	Strategy strategy.Strategy
	// StrategySHA256 names the strategy in the recordings.
	StrategySHA256 string
	// Rules has the bot's money settings. Its Market is read at each step.
	Rules  paper.Rules
	Settle settle.Rule // its Clock is the runner's, and must be set
	Log    io.Writer   // failed reads; never a prediction
}

// Step brings the account up to now, the time the step starts. At a boundary that is still within the
// settle limit it decides. Otherwise it applies the full hours since the
// last step. Boundaries that are past the limit are recorded as missed.
//
// The returned state and events are valid even with an error: they are the
// part that was done, and the next step goes on from there.
func (r Runner) Step(ctx context.Context, now time.Time, s paper.State) (paper.State, []paper.Events, error) {
	newest := candles.WindowOpen(now, r.Strategy.CandleStartHourUTC)
	var events []paper.Events
	// From the last boundary in terms of this strategy, should it decide at
	// other hours than the one before it.
	first := candles.WindowOpen(s.LastBoundary, r.Strategy.CandleStartHourUTC).Add(evaluate.Interval)
	isNew := s.LastBoundary.IsZero()
	if isNew { // the first one since the account was made, that moment included
		first = candles.WindowOpen(s.CheckedTo.Add(-1), r.Strategy.CandleStartHourUTC).Add(evaluate.Interval)
	}
	for b := first; !b.After(newest); b = b.Add(evaluate.Interval) {
		if !now.After(b.Add(r.Settle.Limit)) {
			next, ev, err := r.boundary(ctx, s, b)
			return next, append(events, ev...), err
		}
		if isNew && b.Equal(s.CheckedTo) {
			continue // the account was made in the hour after it, too late for it
		}
		next, ev, err := s.Decide(r.Rules, paper.Decision{Boundary: b, Reason: ReasonMissed})
		if err != nil {
			return s, events, err
		}
		s, events = next, append(events, ev)
	}
	next, ev, err := r.hourly(ctx, s, now)
	if err != nil {
		return s, events, err
	}
	return next, append(events, ev), nil
}

// Next is when to take the next step, after one that ended now in state s: at
// the next boundary, or before it when an hour's funding is due. A boundary
// that came while the step ran is due at once. After a failure it leaves some
// time, but never misses the boundary.
func (r Runner) Next(s paper.State, now time.Time, failed bool) time.Time {
	newest := candles.WindowOpen(now, r.Strategy.CandleStartHourUTC)
	if newest.After(s.LastBoundary) && !newest.Before(s.CheckedTo) && !now.After(newest.Add(r.Settle.Limit)) {
		if failed {
			return now.Add(r.Settle.Retry)
		}
		return now
	}
	boundary := newest.Add(evaluate.Interval)
	hour := s.CheckedTo.Add(time.Hour + hourDelay)
	if again := now.Add(hourDelay); failed && hour.Before(again) {
		hour = again
	}
	if hour.Before(boundary) {
		return hour
	}
	return boundary
}

// hourly applies the full hours up to now and checks the mark. It leaves the
// time from the next boundary on to that.
func (r Runner) hourly(ctx context.Context, s paper.State, now time.Time) (paper.State, paper.Events, error) {
	end := now.Truncate(time.Hour)
	deadline := now.Add(r.Settle.Limit)
	if b := candles.WindowOpen(now, r.Strategy.CandleStartHourUTC).Add(evaluate.Interval); b.Before(deadline) {
		deadline = b
	}
	prices, err := r.prices(ctx, deadline, end)
	if err != nil {
		return s, paper.Events{}, err
	}
	rules, hours, err := r.since(ctx, deadline, s.CheckedTo, end)
	if err != nil {
		return s, paper.Events{}, err
	}
	return s.Advance(rules, hours, paper.Mark{Price: prices.Mark, At: prices.At})
}

// boundary applies the decision at b to the account.
func (r Runner) boundary(ctx context.Context, s paper.State, b time.Time) (paper.State, []paper.Events, error) {
	d, prices, err := r.Decide(ctx, b)
	if err != nil {
		return s, nil, err
	}
	rules, advanced := r.Rules, s
	var events []paper.Events
	if d.Reason == "" {
		var hours []paper.Hour
		rules, hours, err = r.since(ctx, b.Add(r.Settle.Limit), s.CheckedTo, b)
		switch {
		case err != nil && ctx.Err() != nil:
			return s, nil, ctx.Err()
		case err != nil:
			d = r.none(b, ReasonNoData, err)
		default:
			// The outgoing position pays the funding at the boundary.
			var ev paper.Events
			advanced, ev, err = s.Advance(rules, hours, paper.Mark{Price: prices.Mark, At: prices.At})
			if err != nil {
				return s, nil, err
			}
			events = append(events, ev)
		}
	}
	next, ev, err := advanced.Decide(rules, d)
	if err != nil {
		return s, nil, err
	}
	return next, append(events, ev), nil
}

// Decide works out the decision at boundary b, and the prices right after
// its close settled. It knows nothing of an account. Whatever goes wrong
// with the data within the limit is a reason for no decision; an error means
// that ctx ended or a bug.
func (r Runner) Decide(ctx context.Context, b time.Time) (paper.Decision, lighter.Prices, error) {
	none := func(reason string, err error) (paper.Decision, lighter.Prices, error) {
		if ctx.Err() != nil {
			return paper.Decision{}, lighter.Prices{}, ctx.Err()
		}
		return r.none(b, reason, err), lighter.Prices{}, nil
	}

	var settledAt time.Time // when Lighter gave the response that confirmed the close
	settled, err := r.Settle.Candle(ctx, func(ctx context.Context, b time.Time) (lighter.Candle, time.Time, error) {
		candle, at, err := r.Client.CandleEndingAt(ctx, r.MarketID, lighter.Resolution4h, b)
		if err != nil {
			r.logf("read failed: %v", err)
		}
		settledAt = at
		return candle, at, err
	}, b)
	if err != nil {
		return none(ReasonNotSettled, err)
	}
	deadline := b.Add(r.Settle.Limit)
	// First the price: it should be the one of the moment of the decision.
	prices, err := r.prices(ctx, deadline, settledAt)
	if err != nil {
		return none(ReasonNoData, err)
	}
	history, err := retry(ctx, r, deadline, func(ctx context.Context) ([]lighter.Candle, error) {
		return candles.UpTo(ctx, r.Client, r.MarketID, settled, r.Strategy.CandleStartHourUTC, Windows)
	})
	if err != nil {
		return none(ReasonNoData, err)
	}
	result, err := evaluate.Evaluate(r.Strategy, b, Inputs(history, r.Strategy.MinHistoryCandles))
	var input *evaluate.InputError
	if errors.As(err, &input) {
		return none(input.Code, err)
	} else if err != nil {
		return paper.Decision{}, lighter.Prices{}, err
	}
	return paper.Decision{
		Boundary: b, Direction: result.Direction, Close: settled.Close, Price: prices.Last, At: prices.At,
	}, prices, nil
}

// none is the outcome of a boundary without a decision.
func (r Runner) none(b time.Time, reason string, err error) paper.Decision {
	r.logf("no decision at %s: %v", b.Format(time.RFC3339), err)
	return paper.Decision{Boundary: b, Reason: reason}
}

// prices reads the current prices. They must not be from before after: the
// CDN can answer with a response some seconds old.
func (r Runner) prices(ctx context.Context, deadline, after time.Time) (lighter.Prices, error) {
	return retry(ctx, r, deadline, func(ctx context.Context) (lighter.Prices, error) {
		p, err := r.Client.Prices(ctx, r.MarketID)
		if err == nil && p.At.Before(after) {
			err = fmt.Errorf("the prices are of %s, before %s", p.At.Format(time.RFC3339), after.Format(time.RFC3339))
		}
		return p, err
	})
}

// since reads the market's rules and the full hours in [start, end).
func (r Runner) since(ctx context.Context, deadline, start, end time.Time) (paper.Rules, []paper.Hour, error) {
	rules := r.Rules
	var err error
	rules.Market, err = retry(ctx, r, deadline, func(ctx context.Context) (lighter.Specs, error) {
		return r.Client.Specs(ctx, r.MarketID)
	})
	if err != nil || !start.Before(end) {
		return rules, nil, err
	}
	payments := map[int64]lighter.Funding{}
	if _, err := retry(ctx, r, deadline, func(ctx context.Context) (struct{}, error) {
		clear(payments)
		list, err := r.Client.Fundings(ctx, r.MarketID, start, end)
		for _, f := range list {
			payments[f.Time.Unix()] = f
		}
		return struct{}{}, err
	}); err != nil {
		return rules, nil, err
	}
	hours, err := retry(ctx, r, deadline, func(ctx context.Context) ([]paper.Hour, error) {
		ranges, err := r.Client.Candles(ctx, r.MarketID, lighter.Resolution1h, start, end)
		if err != nil {
			return nil, err
		}
		return r.join(start, end, ranges, payments)
	})
	return rules, hours, err
}

// join puts each hour's candle and payment together. What is missing may come
// later, unless the hour after it is over too: one hole in Lighter's data,
// for example after a halt, must not stop the engine for good.
func (r Runner) join(start, end time.Time, ranges []lighter.Candle, payments map[int64]lighter.Funding) ([]paper.Hour, error) {
	candles := map[int64]lighter.Candle{}
	for _, c := range ranges {
		candles[c.OpenTime.Unix()] = c
	}
	var hours []paper.Hour
	for at := start; at.Before(end); at = at.Add(time.Hour) {
		over := at.Add(time.Hour)
		candle, traded := candles[at.Unix()]
		payment, paid := payments[over.Unix()]
		if !traded || !paid {
			if !over.Before(end) {
				return nil, fmt.Errorf("the hour from %s is not complete: candle %t, payment %t", at.Format(time.RFC3339), traded, paid)
			}
			r.logf("WARNING: Lighter has a hole in the hour from %s, counted as none: candle %t, payment %t", at.Format(time.RFC3339), traded, paid)
			payment.Time = over
		}
		hours = append(hours, paper.Hour{Start: at, Low: candle.Low, High: candle.High, NoTrades: !traded, Funding: payment})
	}
	return hours, nil
}

// retry calls read until it succeeds or the deadline passes. It goes on
// after any failure, because the next try may work. Its error is a context
// error only if ctx itself ended.
func retry[T any](ctx context.Context, r Runner, deadline time.Time, read func(context.Context) (T, error)) (T, error) {
	clock := r.Settle.Clock
	var zero T
	var last error
	for !clock.Now().After(deadline) {
		limited, cancel := context.WithTimeout(ctx, deadline.Sub(clock.Now()))
		v, err := read(limited)
		cancel()
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		// The computer may have slept during the read.
		if err == nil && !clock.Now().After(deadline) {
			return v, nil
		}
		if err != nil {
			last = err
			r.logf("read failed: %v", err)
		}
		if err := clock.WaitUntil(ctx, clock.Now().Add(r.Settle.Retry)); err != nil {
			return zero, err
		}
	}
	if last != nil {
		return zero, fmt.Errorf("the limit passed; the last read failed: %s", last.Error())
	}
	return zero, errors.New("the limit passed")
}

func (r Runner) logf(format string, args ...any) {
	fmt.Fprintf(r.Log, format+"\n", args...)
}

// Inputs converts the newest n candles for the evaluator, or all if there
// are fewer. A gap before them does not concern the strategy.
func Inputs(built []lighter.Candle, n int) []evaluate.Candle {
	built = built[max(0, len(built)-n):]
	out := make([]evaluate.Candle, len(built))
	for i, c := range built {
		out[i] = evaluate.Candle{OpenTime: c.OpenTime, Close: c.Close}
	}
	return out
}
