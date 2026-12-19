package settle

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

var rule = Rule{Delay: 2 * time.Second, Retry: 5 * time.Second, Limit: time.Minute}

func TestRule(t *testing.T) {
	first, final := candle(110, 5), candle(111, 6)
	sameClose := candle(110, 6)
	moreVolume := final
	moreVolume.BaseVolume = 1
	fail := errors.New("http 502")
	type reply struct {
		c     lighter.Candle
		err   error
		stale bool          // the response was produced when the one before was
		ahead time.Duration // how far the server's clock is ahead
		takes time.Duration // how long the read takes, or the computer sleeps
	}
	tests := []struct {
		name    string
		start   time.Duration // after the boundary
		replies []reply       // one per read, the last one repeats
		want    lighter.Candle
		after   time.Duration // when the rule decides, after the boundary
		err     error
	}{
		{"settled at once", 0, []reply{{c: final}}, final, 7 * time.Second, nil},
		{"close changes once", 0, []reply{{c: first}, {c: final}}, final, 12 * time.Second, nil},
		{"only the trade id changes", 0, []reply{{c: first}, {c: sameClose}}, sameClose, 12 * time.Second, nil},
		{"changes back", 0, []reply{{c: first}, {c: final}, {c: first}}, first, 17 * time.Second, nil},
		{"volume is not compared", 0, []reply{{c: final}, {c: moreVolume}}, moreVolume, 7 * time.Second, nil},
		{"same response twice", 0, []reply{{c: final}, {c: final, stale: true}, {c: final}}, final, 12 * time.Second, nil},
		{"candle not there yet", 0, []reply{{err: lighter.ErrNoCandle}, {c: final}}, final, 12 * time.Second, nil},
		{"failure between two reads", 0, []reply{{c: final}, {err: fail}, {c: final}}, final, 12 * time.Second, nil},
		{"candle goes away", 0, []reply{{c: final}, {err: lighter.ErrNoCandle}, {c: final}}, final, 17 * time.Second, nil},
		{"started late", 30 * time.Second, []reply{{c: final}}, final, 35 * time.Second, nil},
		{"started after the limit", 61 * time.Second, []reply{{c: final}}, lighter.Candle{}, 61 * time.Second, ErrNotSettled},
		{"one server's clock is ahead", 0, []reply{{c: final, ahead: time.Hour}, {c: final}}, final, 12 * time.Second, nil},
		{"slow reads do not add to the retry time", 0, []reply{{c: final, takes: 3 * time.Second}}, final, 10 * time.Second, nil},
		{"only failures", 0, []reply{{err: fail}}, lighter.Candle{}, 57 * time.Second, ErrNotSettled},
		{"asleep past the limit", 0, []reply{{c: final}, {c: final, takes: time.Hour}}, lighter.Candle{}, time.Hour + 7*time.Second, ErrNotSettled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				boundary := now()
				time.Sleep(tt.start)
				n := 0
				var produced time.Time
				got, err := rule.Candle(t.Context(), func(context.Context, time.Time) (lighter.Candle, time.Time, error) {
					r := tt.replies[min(n, len(tt.replies)-1)]
					n++
					time.Sleep(r.takes)
					if !r.stale {
						produced = now().Add(r.ahead)
					}
					return r.c, produced, r.err
				}, boundary)
				if got != tt.want || !errors.Is(err, tt.err) {
					t.Errorf("Candle = %+v, %v; want %+v, %v", got, err, tt.want, tt.err)
				}
				if after := now().Sub(boundary); after != tt.after {
					t.Errorf("decided %v after the boundary, want %v", after, tt.after)
				}
			})
		})
	}
}

func TestRuleNeverSettles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := int64(0)
		_, err := rule.Candle(t.Context(), func(context.Context, time.Time) (lighter.Candle, time.Time, error) {
			if id++; id == 1 {
				return lighter.Candle{}, time.Time{}, lighter.ErrNoCandle
			}
			return candle(110, id), now(), nil
		}, now())
		// The first read failed, but that is not why it did not settle.
		if !errors.Is(err, ErrNotSettled) || id != 12 || strings.Contains(err.Error(), "failed") {
			t.Errorf("error = %v after %d reads, want ErrNotSettled after 12", err, id)
		}
	})
}

func TestRuleCutsOffLongRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		boundary := now()
		_, err := rule.Candle(t.Context(), func(ctx context.Context, _ time.Time) (lighter.Candle, time.Time, error) {
			<-ctx.Done()
			return lighter.Candle{}, time.Time{}, ctx.Err()
		}, boundary)
		if !errors.Is(err, ErrNotSettled) || now().Sub(boundary) != rule.Limit {
			t.Errorf("error = %v after %v, want ErrNotSettled at the limit", err, now().Sub(boundary))
		}
		// Our ctx is alive, so a caller must not take this for its own
		// deadline. The text still says what happened.
		if errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "the last read failed") {
			t.Errorf("error = %v, want the failure in the text only", err)
		}
	})
}

func TestRuleStopsWithContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		_, err := rule.Candle(ctx, func(context.Context, time.Time) (lighter.Candle, time.Time, error) {
			return candle(110, 5), now(), nil
		}, now())
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNotSettled) {
			t.Errorf("error = %v, want only the context's", err)
		}
	})
}

func TestRuleValidate(t *testing.T) {
	for _, r := range []Rule{
		{},
		{Delay: -1, Retry: time.Second, Limit: time.Minute},
		{Delay: time.Second, Limit: time.Minute},
		{Delay: time.Second, Retry: time.Second, Limit: 2 * time.Second}, // no time for a second read
	} {
		if _, err := r.Candle(context.Background(), nil, time.Now()); err == nil || errors.Is(err, ErrNotSettled) {
			t.Errorf("rule %+v: error = %v, want it rejected", r, err)
		}
	}
	if err := rule.Validate(); err != nil {
		t.Error(err)
	}
}

// jumpClock is a clock that does not wait.
type jumpClock struct{ t time.Time }

func (c *jumpClock) Now() time.Time { return c.t }

func (c *jumpClock) WaitUntil(_ context.Context, t time.Time) error {
	if t.After(c.t) {
		c.t = t
	}
	return nil
}

// A boundary long past settles by its own clock, without waiting.
func TestRuleUsesItsClock(t *testing.T) {
	boundary := time.Date(2025, 1, 10, 4, 0, 0, 0, time.UTC)
	clock := &jumpClock{boundary}
	r := rule
	r.Clock = clock
	start := time.Now()
	got, err := r.Candle(t.Context(), func(ctx context.Context, _ time.Time) (lighter.Candle, time.Time, error) {
		return candle(110, 5), clock.t, ctx.Err()
	}, boundary)
	if err != nil || got != candle(110, 5) {
		t.Errorf("Candle = %+v, %v", got, err)
	}
	if after := clock.t.Sub(boundary); after != 7*time.Second || time.Since(start) > time.Second {
		t.Errorf("decided %v after the boundary in %v, want 7s at once", after, time.Since(start))
	}
}
