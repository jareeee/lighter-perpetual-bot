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

func candle(closePrice float64, tradeID int64) lighter.Candle {
	return lighter.Candle{Open: 100, High: 120, Low: 90, Close: closePrice, LastTradeID: tradeID}
}

func TestProbe(t *testing.T) {
	first, final := candle(110, 5), candle(111, 6)
	fail := errors.New("http 502")
	type reply struct {
		c   lighter.Candle
		err error
	}
	tests := []struct {
		name    string
		replies []reply // one per read, the last one repeats
		want    []Observation
		summary string
	}{
		{"never changes", []reply{{c: final}},
			[]Observation{{final, 0, 20 * time.Second, 5}},
			"did not change from +0s to +20s (5 reads, 0 not ready, 0 errors, longest gap 5s)"},
		{"changes once", []reply{{c: first}, {c: first}, {c: final}},
			[]Observation{{first, 0, 5 * time.Second, 2}, {final, 10 * time.Second, 20 * time.Second, 3}},
			"changed 1 times, last between +5s and +10s (5 reads, 0 not ready, 0 errors, longest gap 5s)\n  +0s to +5s: close 110, trade id 5, open 100, high 120, low 90, volumes 0 and 0\n"},
		// Same close, one more trade: not settled.
		{"only the trade id changes", []reply{{c: first}, {c: candle(110, 6)}},
			[]Observation{{first, 0, 0, 1}, {candle(110, 6), 5 * time.Second, 20 * time.Second, 4}},
			"changed 1 times, last between +0s and +5s"},
		{"changes back", []reply{{c: first}, {c: final}, {c: first}},
			[]Observation{{first, 0, 0, 1}, {final, 5 * time.Second, 5 * time.Second, 1}, {first, 10 * time.Second, 20 * time.Second, 3}},
			"changed 2 times, last between +5s and +10s"},
		{"late and with an error", []reply{{err: lighter.ErrNoCandle}, {err: fail}, {c: final}},
			[]Observation{{final, 10 * time.Second, 20 * time.Second, 3}},
			"did not change from +10s to +20s (3 reads, 1 not ready, 1 errors, longest gap 10s)\n  error: http 502"},
		{"never there", []reply{{err: lighter.ErrNoCandle}}, nil, "never saw the closed candle (0 reads, 5 not ready, 0 errors, longest gap 20s)"},
		{"only one read works", []reply{{c: final}, {err: fail}}, []Observation{{final, 0, 0, 1}},
			"read only once, at +0s (1 reads, 0 not ready, 4 errors, longest gap 20s)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				boundary := now()
				time.Sleep(300 * time.Millisecond) // a real probe starts a little late
				n := 0
				rep, err := Probe(t.Context(), func(_ context.Context, b time.Time) (lighter.Candle, time.Time, error) {
					if !b.Equal(boundary) {
						t.Errorf("read for %v, want %v", b, boundary)
					}
					r := tt.replies[min(n, len(tt.replies)-1)]
					n++
					time.Sleep(200 * time.Millisecond) // the request
					return r.c, now().Truncate(time.Second), r.err
				}, boundary, 5*time.Second, 20*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				if len(rep.Seen) != len(tt.want) {
					t.Fatalf("saw %+v, want %+v", rep.Seen, tt.want)
				}
				for i, o := range rep.Seen {
					if o != tt.want[i] {
						t.Errorf("observation %d = %+v, want %+v", i, o, tt.want[i])
					}
				}
				if !strings.Contains(rep.String(), tt.summary) {
					t.Errorf("report = %q, want it to contain %q", rep, tt.summary)
				}
			})
		})
	}
}

// A computer that sleeps through part of the window must not look like a
// candle that held still.
func TestProbeReportsGap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := 0
		rep, err := Probe(t.Context(), func(context.Context, time.Time) (lighter.Candle, time.Time, error) {
			if n++; n == 3 {
				time.Sleep(time.Hour)
			}
			return candle(110, 5), now(), nil
		}, now(), 5*time.Second, 5*time.Minute)
		if err != nil || rep.Seen[0].Reads != 3 || rep.MaxGap < time.Hour {
			t.Errorf("Probe = %+v, %v; want 3 reads and a gap of an hour", rep, err)
		}
	})
}

func TestProbeStopsWithContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
		defer cancel()
		rep, err := Probe(ctx, func(context.Context, time.Time) (lighter.Candle, time.Time, error) {
			return candle(110, 5), now(), nil
		}, now(), 5*time.Second, time.Minute)
		if !errors.Is(err, context.DeadlineExceeded) || len(rep.Seen) != 1 || rep.Seen[0].Reads != 2 {
			t.Errorf("Probe = %+v, %v; want 2 reads and the deadline", rep, err)
		}
	})
}

func TestWaitUntil(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := now()
		if err := WaitUntil(t.Context(), start.Add(4*time.Hour+time.Second)); err != nil || now().Sub(start) != 4*time.Hour+time.Second {
			t.Errorf("waited %v, %v; want 4h0m1s", now().Sub(start), err)
		}
		if err := WaitUntil(t.Context(), start); err != nil || now().Sub(start) != 4*time.Hour+time.Second {
			t.Errorf("a past time must not wait: %v", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := WaitUntil(ctx, now().Add(time.Hour)); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error = %v, want the deadline", err)
		}
	})
}
