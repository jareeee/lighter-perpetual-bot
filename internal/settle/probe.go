// Package settle deals with when the close of the candle that ends at a
// boundary is final. Lighter can still change it for a moment after the
// boundary.
package settle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// ReadFunc reads the candle that ends at boundary and says when Lighter
// produced the response (see lighter.Client.CandleEndingAt).
type ReadFunc func(ctx context.Context, boundary time.Time) (lighter.Candle, time.Time, error)

// Observation is the candle in a run of reads that all showed the same.
type Observation struct {
	Candle lighter.Candle
	// First and Last are how long after the boundary the first and last
	// read of the run were produced, to the second below.
	First, Last time.Duration
	Reads       int
}

// Report is what a probe saw at one boundary.
type Report struct {
	Boundary time.Time
	Seen     []Observation // in order; more than one if the candle changed
	NotReady int           // reads without the closed candle
	Errors   []string      // reads that failed otherwise
	// MaxGap is the longest stretch without a successful read, between the
	// boundary and the end of the probe. A change and a change back in it
	// would go unseen.
	MaxGap time.Duration
}

// Probe reads the candle that ends at boundary now, and then at every
// multiple of interval after the boundary, up to and including
// boundary+length. A failed read is noted and the probe goes on. The error
// is non-nil only if ctx ended first; the report then has what was seen so
// far.
func Probe(ctx context.Context, read ReadFunc, boundary time.Time, interval, length time.Duration) (Report, error) {
	rep := Report{Boundary: boundary}
	var lastRead time.Duration // after the boundary
	for {
		candle, at, err := read(ctx, boundary)
		switch {
		case ctx.Err() != nil:
			return rep, ctx.Err()
		case errors.Is(err, lighter.ErrNoCandle):
			rep.NotReady++
		case err != nil:
			rep.Errors = append(rep.Errors, err.Error())
		default:
			after := at.Sub(boundary)
			rep.add(candle, after)
			rep.MaxGap = max(rep.MaxGap, after-lastRead)
			lastRead = after
		}
		next := (now().Sub(boundary)/interval + 1) * interval
		if next > length {
			rep.MaxGap = max(rep.MaxGap, length-lastRead)
			return rep, nil
		}
		if err := WaitUntil(ctx, boundary.Add(next)); err != nil {
			return rep, err
		}
	}
}

func (r *Report) add(c lighter.Candle, after time.Duration) {
	if n := len(r.Seen); n > 0 && r.Seen[n-1].Candle == c {
		r.Seen[n-1].Last = after
		r.Seen[n-1].Reads++
		return
	}
	r.Seen = append(r.Seen, Observation{Candle: c, First: after, Last: after, Reads: 1})
}

// String is a summary of the report: one line, and one more per candle seen
// if it changed.
func (r Report) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s ", r.Boundary.UTC().Format(time.RFC3339))
	switch n := len(r.Seen); {
	case n == 0:
		b.WriteString("never saw the closed candle")
	case n == 1 && r.Seen[0].Reads == 1:
		fmt.Fprintf(&b, "read only once, at +%v", r.Seen[0].First)
	case n == 1:
		fmt.Fprintf(&b, "did not change from +%v to +%v", r.Seen[0].First, r.Seen[0].Last)
	default:
		fmt.Fprintf(&b, "changed %d times, last between +%v and +%v", n-1, r.Seen[n-2].Last, r.Seen[n-1].First)
	}
	reads := 0
	for _, o := range r.Seen {
		reads += o.Reads
	}
	fmt.Fprintf(&b, " (%d reads, %d not ready, %d errors, longest gap %v)", reads, r.NotReady, len(r.Errors), r.MaxGap)
	if len(r.Seen) > 1 {
		for _, o := range r.Seen {
			c := o.Candle
			fmt.Fprintf(&b, "\n  +%v to +%v: close %v, trade id %d, open %v, high %v, low %v, volumes %v and %v",
				o.First, o.Last, c.Close, c.LastTradeID, c.Open, c.High, c.Low, c.BaseVolume, c.QuoteVolume)
		}
	}
	for i, e := range r.Errors {
		if i == 3 {
			fmt.Fprintf(&b, "\n  and %d more errors", len(r.Errors)-i)
			break
		}
		fmt.Fprintf(&b, "\n  error: %s", e)
	}
	return b.String()
}

// now is the wall clock without the monotonic reading: that one stops while
// the computer sleeps.
func now() time.Time { return time.Now().Round(0) }

// WaitUntil returns at wall-clock time t, or earlier if ctx ends. It checks
// the clock every second, because timers stand still while the computer
// sleeps.
func WaitUntil(ctx context.Context, t time.Time) error {
	for {
		left := t.Sub(now())
		if left <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(left, time.Second)):
		}
	}
}
