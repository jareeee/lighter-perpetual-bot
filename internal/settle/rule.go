package settle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// ErrNotSettled means the candle did not settle within the rule's limit. The
// boundary gets no decision.
var ErrNotSettled = errors.New("settle: the candle did not settle in time")

// Rule decides when the close of the candle that ends at a boundary is
// final: when two reads in a row show the same close and last trade id.
type Rule struct {
	Delay time.Duration // from the boundary to the first read
	Retry time.Duration // between reads
	// Limit is how long after the boundary the candle must have settled. A
	// decision made later is no longer the strategy's decision.
	Limit time.Duration
}

// Validate checks that the rule can work.
func (r Rule) Validate() error {
	if r.Delay < 0 || r.Retry <= 0 || r.Limit < r.Delay+r.Retry {
		return fmt.Errorf("settle: need delay >= 0, retry > 0 and limit >= delay + retry, got %v, %v and %v", r.Delay, r.Retry, r.Limit)
	}
	return nil
}

// Candle waits until the candle that ends at boundary has settled and
// returns it. It goes on after a failed read, whatever the reason, because
// the next one may work. The error wraps ErrNotSettled if the limit passed,
// together with the last failure if there was one.
func (r Rule) Candle(ctx context.Context, read ReadFunc, boundary time.Time) (lighter.Candle, error) {
	if err := r.Validate(); err != nil {
		return lighter.Candle{}, err
	}
	deadline := boundary.Add(r.Limit)
	// A read must not outlast the limit, for example in the client's pause
	// after a rate limit.
	readCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	var previous lighter.Candle
	var previousAt time.Time // when its response was produced, zero if none
	var lastErr error
	reads := 0
	for next := boundary.Add(r.Delay); !next.After(deadline); next = now().Add(r.Retry) {
		if err := WaitUntil(ctx, next); err != nil {
			return lighter.Candle{}, err
		}
		// The computer may have slept, so look at the clock again here and
		// after the read.
		if now().After(deadline) {
			break
		}
		candle, at, err := read(readCtx, boundary)
		if ctx.Err() != nil {
			return lighter.Candle{}, ctx.Err()
		}
		if now().After(deadline) {
			break
		}
		if err != nil {
			lastErr = err
			if errors.Is(err, lighter.ErrNoCandle) {
				previousAt = time.Time{} // what was read before is in doubt
			}
			continue
		}
		reads++
		if previousAt.IsZero() {
			previous, previousAt = candle, at
			continue
		}
		// The same response again, or an older one, says nothing new.
		if !at.After(previousAt) {
			continue
		}
		if candle.Close == previous.Close && candle.LastTradeID == previous.LastTradeID {
			return candle, nil
		}
		previous, previousAt = candle, at
	}
	err := fmt.Errorf("%w: boundary %s, limit %v, %d good reads", ErrNotSettled, boundary.UTC().Format(time.RFC3339), r.Limit, reads)
	if lastErr != nil {
		err = fmt.Errorf("%w; last failure: %w", err, lastErr)
	}
	return lighter.Candle{}, err
}
