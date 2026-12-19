package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/snapshot"
)

// stepLayout names the directory of a step after the moment it started.
// Names sort by time.
const stepLayout = "20060102T150405.000000000Z"

// partial ends the name of a directory whose step may not be stored.
const partial = ".partial"

// stepFile is the name of the file with a step's stepRecord. It holds money
// settings, so like the responses it must never be committed.
const stepFile = "step.json"

// stepRecord is what a step ran with, besides the responses. A replay takes
// the settings from it and checks itself against the states.
type stepRecord struct {
	StrategySHA256 string
	MarketID       int
	Leverage       float64
	MarginFraction float64
	FeeRate        float64
	Before, After  paper.State
}

// Lighter is how to reach the API.
type Lighter struct {
	BaseURL   string
	Transport http.RoundTripper // nil for the default one
	Timeout   time.Duration     // of one request
	Interval  time.Duration     // the least time between two requests
}

// Recorded is Step, recorded in a directory of its own under root: every
// response, the settings and the states before and after. Call keep once the
// result is stored. Until then Replay ignores the directory, so a step that
// was interrupted does not count.
func (r Runner) Recorded(ctx context.Context, root string, api Lighter, now time.Time, s paper.State) (next paper.State, events []paper.Events, keep func() error, err error) {
	dir := filepath.Join(root, now.UTC().Format(stepLayout))
	recorder, err := snapshot.NewRecorder(dir+partial, api.Transport)
	if err != nil {
		return s, nil, nil, err
	}
	recorder.Now = r.Settle.Clock.Now
	r.Client = lighter.New(api.BaseURL, &http.Client{Transport: recorder, Timeout: api.Timeout}, api.Interval)
	next, events, err = r.Step(ctx, now, s)
	if len(events) > 0 {
		if err := r.writeRecord(filepath.Join(dir+partial, stepFile), s, next); err != nil {
			return s, nil, nil, err // what cannot be replayed is not done
		}
		// Postgres survives a power loss, so what it stores must not be ahead
		// of the recording.
		if err := syncDir(dir + partial); err != nil {
			return s, nil, nil, fmt.Errorf("recording the step: %w", err)
		}
	}
	return next, events, func() error {
		if err := os.Rename(dir+partial, dir); err != nil {
			return fmt.Errorf("keeping the recorded step: %w", err)
		}
		if err := sync(root); err != nil {
			return fmt.Errorf("keeping the recorded step: %w", err)
		}
		return nil
	}, err
}

func (r Runner) writeRecord(name string, before, after paper.State) error {
	data, err := json.Marshal(stepRecord{
		StrategySHA256: r.StrategySHA256,
		MarketID:       r.MarketID,
		Leverage:       r.Rules.Leverage,
		MarginFraction: r.Rules.MarginFraction,
		FeeRate:        r.Rules.FeeRate,
		Before:         before,
		After:          after,
	})
	if err == nil {
		err = os.WriteFile(name, data, 0o600)
	}
	if err != nil {
		return fmt.Errorf("recording the step: %w", err)
	}
	return nil
}

func readRecord(dir string) (stepRecord, error) {
	var rec stepRecord
	data, err := os.ReadFile(filepath.Join(dir, stepFile))
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, fmt.Errorf("%s: %w", filepath.Join(dir, stepFile), err)
	}
	return rec, nil
}

// syncDir writes dir and the files in it through to the disk.
func syncDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := sync(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return sync(dir)
}

func sync(name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
