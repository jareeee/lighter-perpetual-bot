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
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/candles"
	"github.com/jareeee/lighter-perpetual-bot/internal/config"
	"github.com/jareeee/lighter-perpetual-bot/internal/evaluate"
	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/runner"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/snapshot"
	"github.com/jareeee/lighter-perpetual-bot/internal/store"
	"github.com/jareeee/lighter-perpetual-bot/internal/trader"
)

// stepRetry is the time between two tries at a boundary that failed.
const stepRetry = time.Minute

var errDecimals = errors.New("the market has other decimals now: use a new account")

// These are variables for the tests.
var (
	// specsLead is how long before a boundary the market's rules are read.
	// Read at the boundary, they would delay the order.
	specsLead  = time.Minute
	openShadow = func(ctx context.Context, url string) (shadowLedger, error) {
		l, err := store.OpenLive(ctx, url)
		if err != nil {
			return nil, err // not l: a nil *Live is not a nil shadowLedger
		}
		return l, nil
	}
	shadowClock settle.Clock = settle.SystemClock{}
	// shadowInterval keeps to 30 requests a minute, half of what Lighter
	// allows: bot paper has the same IP address and wakes at the same time.
	shadowInterval = 2 * time.Second
)

// shadowTrade runs the live path without an exchange until interrupted. Its
// exit codes are those of paperTrade.
func shadowTrade(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return shadowUntil(ctx, args, stdout, stderr)
}

func shadowUntil(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("shadow", flag.ContinueOnError)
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
			fmt.Fprintln(stderr, "bot shadow: interrupted")
			return 0
		}
		fmt.Fprintf(stderr, "bot shadow: %v\n", err)
		return code
	}
	if fs.NArg() > 0 {
		return fail(2, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	money, err := config.ShadowFromEnv(os.Getenv)
	if err != nil {
		return fail(2, err)
	}
	r, code, err := paperRunner(strategyPath, stderr)
	if err != nil {
		return fail(code, err)
	}
	r.Settle.Clock = shadowClock
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return fail(2, errors.New("set DATABASE_URL"))
	}
	s := shadow{runner: r, money: money, baseURL: *baseURL, steps: filepath.Join(*dir, "shadow", money.AccountID), out: stdout, log: stderr}
	if _, err := snapshot.NewRecorder(s.steps, nil); err != nil {
		return fail(2, err)
	}
	s.client = lighter.New(*baseURL, &http.Client{Timeout: 10 * time.Second}, shadowInterval)
	s.runner.MarketID, err = retryWhile(ctx, stderr, marketRetry, lighter.Transient, func() (int, error) {
		return s.client.PerpMarketID(ctx, strings.TrimSuffix(r.Strategy.Symbol, "USDT"))
	})
	if err != nil {
		return fail(1, err)
	}
	if err := s.readMarket(ctx); err != nil {
		return fail(1, err)
	}
	if money.Leverage*s.market.MinInitialMargin > 1 {
		return fail(2, errors.New("LIVE_LEVERAGE is above Lighter's maximum for the market"))
	}

	s.ledger = &shadowBook{strategy: r.StrategySHA256, link: link[shadowLedger]{id: money.AccountID, log: stderr,
		dial: func(ctx context.Context) (shadowLedger, error) { return openShadow(ctx, url) }}}
	defer s.ledger.close()
	if err := s.ledger.open(ctx); errors.Is(err, store.ErrLocked) {
		return fail(1, err)
	} else if err != nil {
		return fail(2, err)
	}
	s.account, err = s.ledger.conn.Account(ctx, s.wanted(shadowClock.Now().UTC().Truncate(time.Microsecond)))
	if err != nil {
		return fail(1, err)
	}
	fmt.Fprintf(stdout, "shadow account %s  strategy %s…\n", money.AccountID, r.StrategySHA256[:hashPrefix])
	return fail(1, s.run(ctx))
}

// shadow is one run of bot shadow.
type shadow struct {
	runner  runner.Runner
	money   config.Shadow
	baseURL string
	steps   string // the directory of the recordings
	out     io.Writer
	log     io.Writer
	client  *lighter.Client // for what is not recorded
	market  lighter.Specs
	ledger  *shadowBook
	account store.LiveAccount
}

func (s *shadow) wanted(now time.Time) store.LiveAccount {
	return store.LiveAccount{ID: s.money.AccountID, Mode: "shadow", MarketID: s.runner.MarketID, SizeDecimals: s.market.SizeDecimals,
		PriceDecimals: s.market.PriceDecimals, InitialEquity: s.money.InitialEquity, CreatedAt: now}
}

// readMarket reads the market's rules, and tries until ctx ends.
func (s *shadow) readMarket(ctx context.Context) error {
	specs, err := retryWhile(ctx, s.log, marketRetry, func(error) bool { return ctx.Err() == nil }, func() (lighter.Specs, error) {
		return s.client.Specs(ctx, s.runner.MarketID)
	})
	if err != nil {
		return err
	}
	if s.account.ID != "" && (specs.SizeDecimals != s.account.SizeDecimals || specs.PriceDecimals != s.account.PriceDecimals) {
		return errDecimals
	}
	s.market = specs
	return nil
}

// run takes a step at the start and at each boundary, until ctx ends or a
// step cannot be stored.
func (s *shadow) run(ctx context.Context) error {
	clock := s.runner.Settle.Clock
	for {
		now := clock.Now()
		err := s.step(ctx, now)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.ledger.failed != nil {
			return s.ledger.failed
		}
		boundary := candles.WindowOpen(now, s.runner.Strategy.CandleStartHourUTC)
		again := clock.Now().Add(stepRetry)
		if err != nil {
			fmt.Fprintf(s.log, "step %s failed: %v\n", now.UTC().Format(time.RFC3339), err)
		}
		if err != nil && !again.After(boundary.Add(s.runner.Settle.Limit)) {
			if err := clock.WaitUntil(ctx, again); err != nil {
				return err
			}
			continue
		}
		next := boundary.Add(evaluate.Interval)
		fmt.Fprintf(s.log, "next step at %s\n", next.Format(time.RFC3339))
		if err := clock.WaitUntil(ctx, next.Add(-specsLead)); err != nil {
			return err
		}
		// The boundary does not wait for the rules: they seldom change.
		limited, cancel := context.WithTimeout(ctx, next.Sub(clock.Now()))
		err = s.readMarket(limited)
		cancel()
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, errDecimals):
			return err
		case err != nil:
			fmt.Fprintf(s.log, "going on with the market's earlier rules: %v\n", err)
		}
		if err := clock.WaitUntil(ctx, next); err != nil {
			return err
		}
	}
}

// step does what is due at now. It records every response in a directory of
// its own, and starts from what is stored.
func (s *shadow) step(ctx context.Context, now time.Time) error {
	before, err := s.ledger.progress(ctx)
	if err != nil {
		return err
	}
	recorder, err := snapshot.NewRecorder(filepath.Join(s.steps, now.UTC().Format("20060102T150405.000000000Z")), nil)
	if err != nil {
		return err
	}
	clock := s.runner.Settle.Clock
	recorder.Now = clock.Now
	r := s.runner
	r.Client = lighter.New(s.baseURL, &http.Client{Transport: recorder, Timeout: 10 * time.Second}, shadowInterval)
	venue := trader.NewShadow(s.market, s.account.InitialEquity, before.Trades,
		func(ctx context.Context, after time.Time) (lighter.Book, error) {
			return r.Client.Book(ctx, r.MarketID, after)
		},
		func(ctx context.Context, after time.Time) (paper.Mark, error) {
			p, err := r.Client.Prices(ctx, r.MarketID)
			if err == nil && p.At.Before(after) {
				err = lighter.ErrStale
			}
			return paper.Mark{Price: p.Mark, At: p.At}, err
		})
	t := trader.Trader{
		Decide: func(ctx context.Context, b time.Time) (paper.Decision, error) {
			d, prices, err := r.Decide(ctx, b)
			venue.Mark = paper.Mark{Price: prices.Mark, At: prices.At}
			return d, err
		},
		StartHour: r.Strategy.CandleStartHourUTC,
		Limits: live.Limits{Leverage: s.money.Leverage, MarginFraction: s.money.MarginFraction,
			MaxPosition: s.money.MaxPosition, MinEquity: s.money.MinEquity},
		Slippage: s.money.Slippage, Market: s.market, Venue: venue, Ledger: s.ledger, Clock: clock,
		Limit: r.Settle.Limit, Retry: r.Settle.Retry, Log: s.log,
	}
	if err := t.Step(ctx, now, s.account.CreatedAt, before); err != nil {
		return err
	}
	after, err := s.ledger.progress(ctx)
	if err != nil {
		return err
	}
	printProgress(s.out, before, after)
	return nil
}

// printProgress prints the newest boundary if the step has dealt with it.
func printProgress(w io.Writer, before, after live.Progress) {
	d := after.Last
	if d.Boundary.Equal(before.Last.Boundary) && after.Attempts == before.Attempts {
		return
	}
	if d.Reason != "" {
		fmt.Fprintf(w, "%s  no decision: %s\n", d.Boundary.Format(time.RFC3339), d.Reason)
		return
	}
	fmt.Fprintf(w, "%s  direction %+d  target %d steps %s  orders %d  fills %d\n", d.Boundary.Format(time.RFC3339), d.Direction, d.Target,
		d.TargetReason, after.Attempts, len(after.Trades)-len(before.Trades))
}
