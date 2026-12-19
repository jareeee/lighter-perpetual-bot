package runner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/snapshot"
)

// stepLayout names the directory with the responses of a step after the
// moment it started. Names sort by time.
const stepLayout = "20060102T150405.000000000Z"

// Result is what one step did.
type Result struct {
	Start  time.Time
	State  paper.State // after the step
	Events []paper.Events
	Err    error
}

// NewState is a new account. It has no funding or liquidation to catch up on.
func NewState(capital float64, now time.Time) paper.State {
	return paper.State{Account: paper.Account{Wallet: capital}, CheckedTo: now.UTC().Truncate(time.Hour)}
}

// Replay takes a new account through the steps recorded in root, and passes
// each result to each. It needs neither the network nor the time that the
// steps took. From r it uses the strategy, the money settings, the settle
// rule without its clock, and the log.
//
// The results are the recorded ones if all that is the same, and root has
// every step since the account was new.
func Replay(ctx context.Context, r Runner, root string, capital float64, each func(Result)) error {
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
		var base string
		if base, r.MarketID, err = target(recorded); err != nil {
			return fmt.Errorf("replay: step %s: %w", entry.Name(), err)
		}
		if steps++; steps == 1 {
			s = NewState(capital, start)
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

// target finds the API's base path and the market that the recorded requests
// were for.
func target(recorded []snapshot.Snapshot) (base string, marketID int, err error) {
	if len(recorded) == 0 {
		return "", 0, nil // only a missed boundary, or Lighter was out of reach
	}
	first := recorded[0]
	q, err := url.ParseQuery(first.Query)
	if err != nil {
		return "", 0, errors.New("the first request has no valid query")
	}
	marketID, err = strconv.Atoi(q.Get("market_id"))
	if err != nil {
		return "", 0, errors.New("the first request names no market")
	}
	return path.Dir(first.Path), marketID, nil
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
