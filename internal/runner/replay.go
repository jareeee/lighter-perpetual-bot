package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/snapshot"
)

// ErrDiverged means that a replayed step did not do what was recorded: a
// recording is missing or was changed, or the code now decides differently.
var ErrDiverged = errors.New("replay: not what was recorded")

// Result is what one step did.
type Result struct {
	Start  time.Time
	State  paper.State // after the step
	Events []paper.Events
	Err    error
}

// Replay takes the steps recorded in root again, and passes each result to
// each. It needs neither the network nor the time that the steps took. The
// account and the money settings come from the recordings. From r it uses the
// strategy, which must be the recorded one, the settle rule without its
// clock, and the log.
//
// It stops with ErrDiverged at the first step that does not start or end in
// the recorded state.
func Replay(ctx context.Context, r Runner, root string, each func(Result)) error {
	entries, err := os.ReadDir(root) // sorted by name
	if err != nil {
		return fmt.Errorf("replay: %w", err)
	}
	var s paper.State
	steps := 0
	for _, entry := range entries {
		start, err := time.Parse(stepLayout, entry.Name())
		if err != nil {
			continue // not a step, or one whose result was never stored
		}
		recorded, err := readStep(filepath.Join(root, entry.Name()))
		if err != nil {
			return err
		}
		rec, err := readRecord(filepath.Join(root, entry.Name()))
		if err != nil {
			return fmt.Errorf("replay: %w", err)
		}
		if rec.StrategySHA256 != r.StrategySHA256 {
			return fmt.Errorf("replay: step %s was recorded with another strategy", entry.Name())
		}
		r.MarketID = rec.MarketID
		r.Rules = paper.Rules{Leverage: rec.Leverage, MarginFraction: rec.MarginFraction, FeeRate: rec.FeeRate}
		if steps++; steps == 1 {
			s = rec.Before
		}
		if !s.Equal(rec.Before) {
			return fmt.Errorf("%w: step %s does not go on from the one before it; a recording is missing", ErrDiverged, entry.Name())
		}
		base := "" // without responses no request gets an answer anyway
		if len(recorded) > 0 {
			base = path.Dir(recorded[0].Path)
		}
		clock := &replayClock{start}
		replayer := snapshot.NewReplayer(recorded)
		replayer.Served = func(s snapshot.Snapshot) { _ = clock.WaitUntil(ctx, s.FetchedAt) }
		r.Client = lighter.New("http://replay.invalid"+base, &http.Client{Transport: replayer}, 0)
		r.Settle.Clock = clock
		next, events, err := r.Step(ctx, start, s)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !next.Equal(rec.After) {
			return fmt.Errorf("%w: step %s ends in another state", ErrDiverged, entry.Name())
		}
		s = next
		each(Result{Start: start, State: s, Events: events, Err: err})
	}
	if steps == 0 {
		return fmt.Errorf("replay: no recorded steps in %s", root)
	}
	return nil
}

// readStep reads the responses of one step in order. A step over midnight
// has two files. Rate limits are left out: the client would pause for them in
// real time, and the read after them is what counted.
func readStep(dir string) ([]snapshot.Snapshot, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("replay: %w", err)
	}
	var all []snapshot.Snapshot
	for _, name := range files { // Glob sorts them
		part, err := snapshot.Read(name)
		if err != nil {
			return nil, fmt.Errorf("replay: %w", err)
		}
		all = append(all, part...)
	}
	all = slices.DeleteFunc(all, func(s snapshot.Snapshot) bool { return s.Status == http.StatusTooManyRequests })
	return all, nil
}

// replayClock jumps to the time it should wait for, and to the time at which
// each response had arrived.
type replayClock struct{ t time.Time }

func (c *replayClock) Now() time.Time { return c.t }

func (c *replayClock) WaitUntil(ctx context.Context, t time.Time) error {
	if t.After(c.t) {
		c.t = t
	}
	return ctx.Err()
}
