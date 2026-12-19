package runner

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/snapshot"
)

// Lighter is how to reach the API.
type Lighter struct {
	BaseURL   string
	Transport http.RoundTripper // nil for the default one
	Timeout   time.Duration     // of one request
	Interval  time.Duration     // the least time between two requests
}

// Recorded is Step with every response recorded in a directory of its own
// under root. Call keep once the result is stored. Until then Replay ignores
// the directory, so a step that was interrupted does not count.
func (r Runner) Recorded(ctx context.Context, root string, api Lighter, now time.Time, s paper.State) (next paper.State, events []paper.Events, keep func() error, err error) {
	dir := filepath.Join(root, now.UTC().Format(stepLayout))
	partial := dir + ".partial"
	recorder, err := snapshot.NewRecorder(partial, api.Transport)
	if err != nil {
		return s, nil, nil, err
	}
	recorder.Now = r.Settle.Clock.Now
	r.Client = lighter.New(api.BaseURL, &http.Client{Transport: recorder, Timeout: api.Timeout}, api.Interval)
	next, events, err = r.Step(ctx, now, s)
	return next, events, func() error {
		if err := os.Rename(partial, dir); err != nil {
			return fmt.Errorf("keeping the recorded step: %w", err)
		}
		return nil
	}, err
}
