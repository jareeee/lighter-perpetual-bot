package main

import (
	"context"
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

	"github.com/jareeee/lighter-perpetual-bot/internal/config"
	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/runner"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/snapshot"
	"github.com/jareeee/lighter-perpetual-bot/internal/store"
)

// ledger is the part of store.Store that bot paper uses.
type ledger interface {
	connection
	Account(ctx context.Context, id string, marketID int, capital float64, now time.Time) (paper.State, error)
	Write(ctx context.Context, id, strategySHA256 string, before, after paper.State, events []paper.Events) error
}

// These are variables for the tests.
var (
	openLedger = func(ctx context.Context, url string) (ledger, error) {
		s, err := store.Open(ctx, url)
		if err != nil {
			return nil, err // not s: a nil *Store is not a nil ledger
		}
		return s, nil
	}
	paperClock settle.Clock = settle.SystemClock{}
)

// paperTrade runs the paper engine until interrupted. Exit codes: 0
// interrupted, 1 the strategy is invalid, the account or the market cannot be
// used or a step could not be stored, 2 usage, settings or no database.
func paperTrade(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return paperUntil(ctx, args, stdout, stderr)
}

func paperUntil(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("paper", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var strategyPath string
	fs.Func("strategy", "strategy `file` (default $STRATEGY_PATH)", once(&strategyPath))
	dir := fs.String("snapshots", snapshotDir(), "`directory` for the raw responses")
	baseURL := fs.String("url", lighter.DefaultBaseURL, "API base `URL`")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	fail := func(code int, err error) int {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(stderr, "bot paper: interrupted")
			return 0
		}
		fmt.Fprintf(stderr, "bot paper: %v\n", err)
		return code
	}
	if fs.NArg() > 0 {
		return fail(2, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	money, err := config.PaperFromEnv(os.Getenv)
	if err != nil {
		return fail(2, err)
	}
	r, code, err := paperRunner(strategyPath, stderr)
	if err != nil {
		return fail(code, err)
	}
	r.Rules = paper.Rules{Leverage: money.Leverage, MarginFraction: money.MarginFraction, FeeRate: money.FeeRate}
	r.Settle.Clock = paperClock
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return fail(2, errors.New("set DATABASE_URL"))
	}

	// Find out now that the responses cannot be recorded, not at each step.
	steps := stepsDir(*dir, money.AccountID)
	if _, err := snapshot.NewRecorder(steps, nil); err != nil {
		return fail(2, err)
	}
	// The market comes before the database: the lookup can wait out a long
	// outage, and a connection or a new account would grow old meanwhile.
	// The strategy names the market as ETHUSDT, Lighter by the base asset.
	client := lighter.New(*baseURL, &http.Client{Timeout: 10 * time.Second}, requestInterval)
	r.MarketID, err = retryWhile(ctx, stderr, marketRetry, lighter.Transient, func() (int, error) {
		return client.PerpMarketID(ctx, strings.TrimSuffix(r.Strategy.Symbol, "USDT"))
	})
	if err != nil {
		return fail(1, err)
	}

	b := newBook(url, money.AccountID, r.StrategySHA256, stderr)
	defer b.close()
	if err := b.open(ctx); errors.Is(err, store.ErrLocked) {
		return fail(1, err)
	} else if err != nil {
		return fail(2, err)
	}
	state, err := b.conn.Account(ctx, money.AccountID, r.MarketID, money.InitialCapital, paperClock.Now().Truncate(time.Hour))
	if err != nil {
		return fail(1, err)
	}
	if err := runner.Recover(steps, state); err != nil {
		return fail(1, err)
	}

	fmt.Fprintf(stdout, "paper account %s  strategy %s…\n", money.AccountID, b.strategy[:hashPrefix])
	api := runner.Lighter{BaseURL: *baseURL, Timeout: 10 * time.Second, Interval: requestInterval}
	err = r.Live(ctx, steps, api, state, b.save, func(res runner.Result, wake time.Time) {
		printEvents(stdout, res.Events)
		if res.Err != nil {
			fmt.Fprintf(stderr, "step %s failed: %v\n", res.Start.Format(time.RFC3339), res.Err)
		}
		fmt.Fprintf(stderr, "next step at %s\n", wake.Format(time.RFC3339))
	})
	return fail(1, err)
}

// book stores the steps of one account.
type book struct {
	link[ledger]
	strategy string
}

func newBook(url, id, strategy string, log io.Writer) *book {
	dial := func(ctx context.Context) (ledger, error) { return openLedger(ctx, url) }
	return &book{link: link[ledger]{id: id, log: log, dial: dial}, strategy: strategy}
}

// save stores one step. It is a runner.SaveFunc.
func (b *book) save(ctx context.Context, before, after paper.State, events []paper.Events) error {
	return b.write(ctx, func(ctx context.Context, l ledger) error {
		return l.Write(ctx, b.id, b.strategy, before, after, events)
	})
}
