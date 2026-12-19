package runner

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

func TestLive(t *testing.T) {
	start := b0.Add(-30 * time.Minute)
	e := &exchange{t: start}
	outage := b0.Add(90 * time.Minute)
	e.fail = func(_ string, _ map[string]string, at time.Time) error {
		if at.After(outage) && at.Before(outage.Add(time.Hour)) {
			return errors.New("offline")
		}
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	root := t.TempDir()
	stored := NewState(10000, start)
	var saved, live, replayed []string
	err := exampleRunner(t, e).Live(ctx, root, Lighter{BaseURL: "http://lighter.test/api/v1", Transport: e}, stored,
		func(_ context.Context, before, after paper.State, events []paper.Events) error {
			if before != stored {
				t.Errorf("a step starts from %+v, but %+v is stored", before, stored)
			}
			stored = after
			saved = append(saved, summary(events))
			return nil
		},
		func(res Result, wake time.Time) {
			if res.State != stored {
				t.Errorf("result %+v, but %+v is stored", res.State, stored)
			}
			if !wake.After(e.t) {
				t.Errorf("step at %v: the next one is at %v, not after %v", res.Start, wake, e.t)
			}
			if res.Err == nil {
				live = append(live, summary(res.Events))
			}
			if e.t.After(b0.Add(13 * time.Hour)) {
				cancel()
			}
		})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Live = %v, want canceled", err)
	}
	if all := strings.Join(saved, "; "); !strings.HasPrefix(all, "; open +1 10, decided 04h; pay 5; pay 5") ||
		strings.Count(all, "pay") != 13 || !strings.Contains(all, "decided 16h") {
		t.Errorf("steps = %q", all)
	}
	if err := Replay(t.Context(), exampleRunner(t, nil), root, 10000, func(res Result) { replayed = append(replayed, summary(res.Events)) }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, live) || !reflect.DeepEqual(saved, replayed) {
		t.Errorf("saved    %q\nlive     %q\nreplayed %q", saved, live, replayed)
	}
}

// What is not stored did not happen: the recording must not count.
func TestLiveStopsWhenNotStored(t *testing.T) {
	e, root, full := &exchange{t: b0}, t.TempDir(), errors.New("disk full")
	err := exampleRunner(t, e).Live(t.Context(), root, Lighter{BaseURL: "http://lighter.test/api/v1", Transport: e}, fresh(b0),
		func(context.Context, paper.State, paper.State, []paper.Events) error { return full },
		func(Result, time.Time) { t.Error("a step that was not stored was reported") })
	entries, _ := os.ReadDir(root)
	if !errors.Is(err, full) || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".partial") {
		t.Errorf("Live = %v, recordings %v", err, entries)
	}
}
