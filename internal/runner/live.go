package runner

import (
	"context"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// SaveFunc stores one step: the state it started from, the state after it
// and what it did.
type SaveFunc func(ctx context.Context, before, after paper.State, events []paper.Events) error

// Live takes step after step from state s, until ctx ends or a step cannot
// be stored. It records each under root, stores it with save, and only then
// keeps the recording and passes the result to each. It returns ctx's error,
// or save's.
func (r Runner) Live(ctx context.Context, root string, api Lighter, s paper.State, save SaveFunc, each func(Result, time.Time)) error {
	clock := r.Settle.Clock
	for {
		now := clock.Now()
		next, events, keep, err := r.Recorded(ctx, root, api, now, s)
		if ctx.Err() != nil {
			return ctx.Err() // a step that was cut short is taken again
		}
		// A step that failed outright did nothing. Its recording is not
		// kept, so a replay does not see it either.
		if len(events) > 0 {
			if err := save(ctx, s, next, events); err != nil {
				return err
			}
			if err := keep(); err != nil {
				return err
			}
			s = next
		}
		wake := Next(s, r.Strategy.CandleStartHourUTC, clock.Now(), err != nil)
		each(Result{Start: now, State: s, Events: events, Err: err}, wake)
		if err := clock.WaitUntil(ctx, wake); err != nil {
			return err
		}
	}
}
