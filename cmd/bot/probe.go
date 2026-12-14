package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/snapshot"
)

// lateLimit is how late a probe may start, for example because the computer
// slept, and still say something about the moments after the boundary.
const lateLimit = 10 * time.Second

// gapLimit is the longest stretch without a read that a boundary may have
// and still count as measured.
const gapLimit = 30 * time.Second

// marketRetry is the time between tries to look up the market while Lighter
// cannot be reached. It is a variable for the tests.
var marketRetry = 30 * time.Second

// probeSettle measures how long Lighter's 4h candle keeps changing after it
// ends. It watches the next 4h boundaries one after the other and prints a
// report for each, until it has measured enough of them. Exit codes: 0
// done, 1 interrupted or no market, 2 usage or I/O.
func probeSettle(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("probe-settle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	count := fs.Int("boundaries", 6, "how many 4h boundaries to measure")
	symbol := fs.String("symbol", "ETH", "perp `symbol`")
	dir := fs.String("snapshots", snapshotDir(), "`directory` for the raw responses")
	interval := fs.Duration("interval", 5*time.Second, "time between reads")
	length := fs.Duration("for", 5*time.Minute, "how long to watch after each boundary")
	baseURL := fs.String("url", lighter.DefaultBaseURL, "API base `URL`")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	step := lighter.Resolution4h.Duration()
	if fs.NArg() > 0 || *count < 1 || *interval < lighter.DefaultInterval || *length < *interval || *length >= step {
		fmt.Fprintf(stderr, "bot probe-settle: need no arguments, --boundaries >= 1 and %v <= --interval <= --for < %v\n", lighter.DefaultInterval, step)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	recorder, err := snapshot.NewRecorder(*dir, nil)
	if err != nil {
		fmt.Fprintf(stderr, "bot probe-settle: %v\n", err)
		return 2
	}
	client := lighter.New(*baseURL, &http.Client{Transport: recorder, Timeout: 10 * time.Second}, lighter.DefaultInterval)
	market, err := whenReachable(ctx, stdout, marketRetry, func() (int, error) {
		return client.PerpMarketID(ctx, *symbol)
	})
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "bot probe-settle: interrupted")
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "bot probe-settle: %v\n", err)
		return 1
	}
	read := func(ctx context.Context, boundary time.Time) (lighter.Candle, time.Time, error) {
		return client.CandleEndingAt(ctx, market, lighter.Resolution4h, boundary)
	}

	for done := 0; done < *count; {
		boundary := time.Now().UTC().Truncate(step).Add(step)
		fmt.Fprintf(stdout, "waiting for %s (%d of %d done)\n", boundary.Format(time.RFC3339), done, *count)
		if err := settle.WaitUntil(ctx, boundary); err != nil {
			fmt.Fprintln(stderr, "bot probe-settle: interrupted")
			return 1
		}
		if late := time.Since(boundary); late > lateLimit {
			fmt.Fprintf(stdout, "%s missed: %v late, the computer was probably asleep\n", boundary.Format(time.RFC3339), late.Round(time.Second))
			continue
		}
		report, err := settle.Probe(ctx, read, boundary, *interval, *length)
		fmt.Fprintln(stdout, report)
		if err != nil {
			fmt.Fprintln(stderr, "bot probe-settle: interrupted")
			return 1
		}
		if report.MaxGap > gapLimit {
			fmt.Fprintf(stdout, "  not counted: no read for %v\n", report.MaxGap)
			continue
		}
		done++
	}
	return 0
}

// whenReachable calls f until it does anything but fail because Lighter
// cannot be reached, with a pause in between. It stops early if ctx ends.
func whenReachable[T any](ctx context.Context, out io.Writer, pause time.Duration, f func() (T, error)) (T, error) {
	for {
		v, err := f()
		if !lighter.Transient(err) {
			return v, err
		}
		// After a rate limit the client itself may wait longer.
		fmt.Fprintf(out, "%v; trying again in %v or more\n", err, pause)
		if err := settle.WaitUntil(ctx, time.Now().Add(pause)); err != nil {
			return v, err
		}
	}
}
