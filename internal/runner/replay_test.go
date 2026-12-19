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
		MarketID:       7,
		Strategy:       example,
		StrategySHA256: "dummy",
		Rules:          paper.Rules{Leverage: 2, MarginFraction: 0.5, FeeRate: 0.001},
		Settle:         settle.Rule{Delay: 5 * time.Second, Retry: 5 * time.Second, Limit: 15 * time.Minute, Clock: clock},
		Log:            io.Discard,
	}
}

func TestReplayRepeatsTheSteps(t *testing.T) {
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
	s := fresh(start)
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
		if err := Replay(t.Context(), exampleRunner(t, nil), root, func(res Result) { got = append(got, res) }); err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("replayed %d steps, want %d", len(got), len(want))
		}
		for i := range got {
			if g, w := got[i], want[i]; !g.Start.Equal(w.Start) || !g.State.Equal(w.State) || !reflect.DeepEqual(g.Events, w.Events) || (g.Err == nil) != (w.Err == nil) {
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

// record takes n hourly steps and returns their directories.
func record(t *testing.T, root string, n int) []string {
	t.Helper()
	e, s := &exchange{t: b0.Add(time.Hour + 5*time.Minute)}, held()
	var dirs []string
	for range n {
		dirs = append(dirs, filepath.Join(root, e.t.Format(stepLayout)))
		next, _, keep, err := exampleRunner(t, e).Recorded(t.Context(), root, Lighter{BaseURL: "http://lighter.test/other/path", Transport: e}, e.t, s)
		if err == nil {
			err = keep()
		}
		if err != nil {
			t.Fatal(err)
		}
		s, e.t = next, e.t.Truncate(time.Hour).Add(time.Hour+5*time.Minute)
	}
	return dirs
}

func TestReplayRefuses(t *testing.T) {
	remove := func(name string) func(*testing.T, []string) {
		return func(t *testing.T, dirs []string) {
			if err := os.RemoveAll(filepath.Join(dirs[1], name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	change := func(name, old, new string) func(*testing.T, []string) {
		return func(t *testing.T, dirs []string) {
			file := filepath.Join(dirs[1], name)
			data, err := os.ReadFile(file)
			if err != nil || !strings.Contains(string(data), old) {
				t.Fatalf("no %q in %s, %v", old, file, err)
			}
			if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(data), old, new)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	tests := []struct {
		name   string
		damage func(*testing.T, []string)
		steps  int // replayed before it stops
		want   string
		is     error
	}{
		{"a missing step", remove(""), 1, "a recording is missing", ErrDiverged},
		{"a missing response", remove("2026-01-02.jsonl"), 1, "ends in another state", ErrDiverged},
		{"a changed response", change("2026-01-02.jsonl", "0.5", "0.6"), 1, "ends in another state", ErrDiverged},
		{"a damaged response", change("2026-01-02.jsonl", "{", ""), 1, "line 1", nil},
		{"no record", remove(stepFile), 1, "no such file", os.ErrNotExist},
		{"a damaged record", change(stepFile, "{", ""), 1, stepFile, nil},
		{"another strategy", change(stepFile, `"StrategySHA256":"dummy"`, `"StrategySHA256":"other"`), 1, "another strategy", nil},
		{"nothing was kept", func(t *testing.T, dirs []string) {
			for _, dir := range dirs {
				if err := os.Rename(dir, dir+partial); err != nil {
					t.Fatal(err)
				}
			}
		}, 0, "no recorded steps", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			tt.damage(t, record(t, root, 3))
			steps := 0
			err := Replay(t.Context(), exampleRunner(t, nil), root, func(Result) { steps++ })
			if err == nil || !strings.Contains(err.Error(), tt.want) || tt.is != nil && !errors.Is(err, tt.is) || steps != tt.steps {
				t.Errorf("error = %v after %d steps, want it to contain %q after %d", err, steps, tt.want, tt.steps)
			}
		})
	}
	if err := Replay(t.Context(), exampleRunner(t, nil), filepath.Join(t.TempDir(), "none"), nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error = %v, want not exist", err)
	}
}

// The account's settings may change between two steps.
func TestReplayUsesTheRecordedSettings(t *testing.T) {
	root := t.TempDir()
	record(t, root, 2)
	r := exampleRunner(t, nil)
	r.Rules, r.MarketID = paper.Rules{}, 0
	steps := 0
	if err := Replay(t.Context(), r, root, func(Result) { steps++ }); err != nil || steps != 2 {
		t.Errorf("Replay = %v after %d steps", err, steps)
	}
}
