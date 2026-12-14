package main

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/candles"
	"github.com/jareeee/lighter-perpetual-bot/internal/evaluate"
	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/snapshot"
	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// windows is how many 12H candles fetch asks for: one request's worth of
// source candles. It does not depend on the strategy's min_history_candles,
// because that number is secret and fetch prints this one.
const windows = 160

// requestInterval is a variable for the tests.
var requestInterval = lighter.DefaultInterval

// fetch gets the 12H candles for one boundary from Lighter and runs the
// strategy's input checks on them. It never computes a prediction. Exit
// codes: 0 the checks pass, 1 they fail, there is no settled candle or the
// strategy is invalid, 2 usage, or a file or directory that cannot be used.
func fetch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var strategyPath string
	fs.Func("strategy", "strategy `file` (default $STRATEGY_PATH)", once(&strategyPath))
	wait := fs.Bool("wait", false, "wait for the next boundary instead of taking the newest one")
	// No default until the settle measurement is done.
	delay := fs.Duration("delay", -1, "time from the boundary to the first read (required)")
	retry := fs.Duration("retry", 5*time.Second, "time between reads")
	limit := fs.Duration("limit", 15*time.Minute, "give up this long after the boundary, or after now without --wait")
	dir := fs.String("snapshots", snapshotDir(), "`directory` for the raw responses")
	baseURL := fs.String("url", lighter.DefaultBaseURL, "API base `URL`")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintf(stderr, "bot fetch: %v\n", err)
		return code
	}
	strategyPath = cmp.Or(strategyPath, os.Getenv("STRATEGY_PATH"))
	switch {
	case fs.NArg() > 0:
		return fail(2, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	case strategyPath == "":
		return fail(2, errors.New("give --strategy or set STRATEGY_PATH"))
	case *delay < 0:
		return fail(2, errors.New("give --delay, 0s or more"))
	}
	rule := settle.Rule{Delay: *delay, Retry: *retry, Limit: *limit}
	if err := rule.Validate(); err != nil {
		return fail(2, err)
	}

	s, sum, err := strategy.Load(strategyPath)
	var inv *strategy.InvalidError
	if errors.As(err, &inv) { // its reason names no values
		return fail(1, fmt.Errorf("strategy file: %w", err))
	} else if err != nil {
		return fail(2, err)
	}
	// Find out now, not after the wait, that the candles cannot be built.
	if _, err := candles.Build12H(nil, s.CandleStartHourUTC); err != nil {
		return fail(1, err)
	}
	if s.MinHistoryCandles > windows {
		return fail(1, fmt.Errorf("the strategy needs more than the %d candles fetch gets", windows))
	}
	recorder, err := snapshot.NewRecorder(*dir, nil)
	if err != nil {
		return fail(2, err)
	}
	client := lighter.New(*baseURL, &http.Client{Transport: recorder, Timeout: 10 * time.Second}, requestInterval)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	boundary, rule := target(time.Now(), s.CandleStartHourUTC, *wait, rule)
	id := fmt.Sprintf("strategy %s…  boundary %s", hex.EncodeToString(sum[:])[:hashPrefix], boundary.Format(time.RFC3339))
	fmt.Fprintln(stdout, id)
	built, err := history(ctx, client, stdout, s, rule, boundary)
	if ctx.Err() != nil {
		return fail(1, errors.New("interrupted"))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fail(1, fmt.Errorf("the limit passed: %w", err))
	}
	if err != nil {
		return fail(1, err)
	}

	result, code := "ok", 0
	if err := evaluate.CheckInputs(s, boundary, inputs(built, s.MinHistoryCandles)); err != nil {
		var input *evaluate.InputError
		if !errors.As(err, &input) {
			return fail(1, err)
		}
		result, code = input.Code, fail(1, err)
	}
	fmt.Fprintf(stdout, "%s  12H candles %d/%d  inputs %s\n", id, len(built), windows, result)
	return code
}

// target picks the boundary. The newest one may be hours ago, which the
// rule would reject as too late. Nothing is decided on it, so its limit
// counts from now.
func target(now time.Time, startHour int, wait bool, rule settle.Rule) (time.Time, settle.Rule) {
	now = now.Round(0)
	boundary := candles.WindowOpen(now, startHour)
	if wait {
		return boundary.Add(evaluate.Interval), rule
	}
	rule.Limit += now.Sub(boundary)
	return boundary, rule
}

// history waits until the close at boundary has settled and returns the 12H
// candles up to it. All of it must be done within the rule's limit.
func history(ctx context.Context, client *lighter.Client, out io.Writer, s strategy.Strategy, rule settle.Rule, boundary time.Time) ([]lighter.Candle, error) {
	deadline := boundary.Add(rule.Limit)
	limited, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	// The strategy names the market the way the exchange it was trained on
	// does, such as ETHUSDT. Lighter names it by the base asset.
	symbol := strings.TrimSuffix(s.Symbol, "USDT")
	market, err := retryWhile(limited, out, rule.Retry, lighter.Transient, func() (int, error) {
		return client.PerpMarketID(limited, symbol)
	})
	if err != nil {
		return nil, err
	}
	settled, err := rule.Candle(ctx, func(ctx context.Context, boundary time.Time) (lighter.Candle, time.Time, error) {
		candle, at, err := client.CandleEndingAt(ctx, market, lighter.Resolution4h, boundary)
		if err != nil {
			fmt.Fprintf(out, "read failed: %v\n", err)
		}
		return candle, at, err
	}, boundary)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(out, "close confirmed at %s\n", time.Now().UTC().Format(time.RFC3339))

	// Like the rule, go on after any failure: the next try may work.
	always := func(error) bool { return true }
	built, err := retryWhile(limited, out, rule.Retry, always, func() ([]lighter.Candle, error) {
		return candles.UpTo(limited, client, market, settled, s.CandleStartHourUTC, windows)
	})
	if err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	// The deadline of limited stands still while the computer sleeps.
	if time.Now().Round(0).After(deadline) {
		return nil, fmt.Errorf("history: %w", context.DeadlineExceeded)
	}
	return built, nil
}

// inputs converts the newest n candles for the evaluator, or all if there
// are fewer. A gap before them does not concern the strategy.
func inputs(built []lighter.Candle, n int) []evaluate.Candle {
	built = built[max(0, len(built)-n):]
	out := make([]evaluate.Candle, len(built))
	for i, c := range built {
		out[i] = evaluate.Candle{OpenTime: c.OpenTime, Close: c.Close}
	}
	return out
}

// snapshotDir is the default directory for raw responses.
func snapshotDir() string {
	return cmp.Or(os.Getenv("SNAPSHOT_DIR"), "data/snapshots")
}
