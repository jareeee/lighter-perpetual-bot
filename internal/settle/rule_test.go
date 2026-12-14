package settle

import (
	"context"
	"errors"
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
		{"only failures", 0, []reply{{err: fail}}, lighter.Candle{}, 57 * time.Second, fail},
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
						produced = now()
					}
					return r.c, produced, r.err
				}, boundary)
				if got != tt.want || !errors.Is(err, tt.err) || (tt.err != nil) != errors.Is(err, ErrNotSettled) {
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
			id++
			return candle(110, id), now(), nil
		}, now())
		if !errors.Is(err, ErrNotSettled) || id != 12 {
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
		if !errors.Is(err, ErrNotSettled) || now().Sub(boundary) > rule.Limit+rule.Retry {
			t.Errorf("error = %v after %v, want ErrNotSettled at the limit", err, now().Sub(boundary))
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
		{Delay: time.Second, Retry: time.Second, Limit: time.Second}, // no time for a second read
	} {
		if _, err := r.Candle(context.Background(), nil, time.Now()); err == nil || errors.Is(err, ErrNotSettled) {
			t.Errorf("rule %+v: error = %v, want it rejected", r, err)
		}
	}
	if err := rule.Validate(); err != nil {
		t.Error(err)
	}
}
