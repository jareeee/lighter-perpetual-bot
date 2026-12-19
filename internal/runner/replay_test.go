package runner

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// exampleRunner runs the example strategy on clock.
func exampleRunner(t *testing.T, clock settle.Clock) Runner {
	t.Helper()
	example, _, err := strategy.Load("../../examples/strategy.example.json")
	if err != nil {
		t.Fatal(err)
	}
	return Runner{
		MarketID: 7,
		Strategy: example,
		Rules:    paper.Rules{Leverage: 2, MarginFraction: 0.5, FeeRate: 0.001},
		Settle:   settle.Rule{Delay: 5 * time.Second, Retry: 5 * time.Second, Limit: 15 * time.Minute, Clock: clock},
		Log:      io.Discard,
	}
}

func TestReplayRepeatsTheSteps(t *testing.T) {
	const capital = 10000
	start := b0.Add(-90 * time.Minute)
	e := &exchange{t: start}
	requests := 0
	e.fail = func(_ string, _ map[string]string, at time.Time) error {
		requests++
		// No answer to every seventh request, and an outage over 16:00.
		if outage := b0.Add(11*time.Hour + 50*time.Minute); requests%7 == 0 || at.After(outage) && at.Before(outage.Add(time.Hour)) {
			return errors.New("offline")
		}
		return nil
	}
	r, root := exampleRunner(t, e), t.TempDir()
	api := Lighter{BaseURL: "http://lighter.test/api/v1", Transport: e}

	var want []Result
	s := NewState(capital, start)
	for e.t.Before(b0.Add(50 * time.Hour)) {
		if e.t.After(b0.Add(20*time.Hour)) && e.t.Before(b0.Add(25*time.Hour)) {
			e.t = b0.Add(25 * time.Hour) // asleep over 04:00
		}
		now := e.t
		next, events, keep, err := r.Recorded(t.Context(), root, api, now, s)
		if len(events) > 0 {
			if err := keep(); err != nil {
				t.Fatal(err)
			}
			s = next
			want = append(want, Result{Start: now, State: s, Events: events, Err: err})
		}
		_ = e.WaitUntil(t.Context(), r.Next(s, e.t, err != nil))
	}

	var got []Result
	for range 2 {
		got = nil
		if err := Replay(t.Context(), exampleRunner(t, nil), root, capital, func(res Result) { got = append(got, res) }); err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("replayed %d steps, want %d", len(got), len(want))
		}
		for i := range got {
			if g, w := got[i], want[i]; !g.Start.Equal(w.Start) || g.State != w.State || !reflect.DeepEqual(g.Events, w.Events) || (g.Err == nil) != (w.Err == nil) {
				t.Errorf("step %v:\n got %+v %q %v\nwant %+v %q %v", w.Start, g.State, summary(g.Events), g.Err, w.State, summary(w.Events), w.Err)
			}
		}
	}
	// The run must have had what it is meant to test.
	var all []string
	for _, res := range want {
		all = append(all, summary(res.Events))
	}
	for _, part := range []string{"open +1", "close +1", "pay", "decided 16h not_settled", "decided 04h missed"} {
		if !strings.Contains(strings.Join(all, "\n"), part) {
			t.Errorf("no %q in the run:\n%s", part, strings.Join(all, "\n"))
		}
	}
}

// After a 429 the client pauses on the system clock. A replay must not.
func TestReadStepLeavesOutRateLimits(t *testing.T) {
	dir := t.TempDir()
	body := `{"path": "/a", "status": 429}` + "\n" + `{"path": "/b", "status": 200}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "2026-01-02.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readStep(dir); err != nil || len(got) != 1 || got[0].Path != "/b" {
		t.Errorf("readStep = %+v, %v; want only /b", got, err)
	}
}

func TestReplayRefuses(t *testing.T) {
	step := b0.Format(stepLayout)
	tests := []struct {
		name, dir, body, want string
	}{
		{"no steps", "", "", "no recorded steps"},
		{"only a step that was not kept", step + ".partial", "", "no recorded steps"},
		{"a damaged file", step, "{", "line 1"},
		{"no market", step, `{"path": "/candles", "query": "a=b"}`, "names no market"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if tt.dir != "" {
				if err := os.Mkdir(filepath.Join(root, tt.dir), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, tt.dir, "2026-01-02.jsonl"), []byte(tt.body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := Replay(t.Context(), exampleRunner(t, nil), root, 1, func(Result) { t.Error("a step was replayed") })
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
	if err := Replay(t.Context(), exampleRunner(t, nil), filepath.Join(t.TempDir(), "none"), 1, nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error = %v, want not exist", err)
	}
}
