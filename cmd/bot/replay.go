package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/config"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/runner"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// paperSettle is the settle rule of bot paper, and so of bot replay. Its
// delay comes from the measurement in docs/plans/phase-2.md.
var paperSettle = settle.Rule{Delay: 5 * time.Second, Retry: 5 * time.Second, Limit: 15 * time.Minute}

// replay runs the paper engine on recorded steps. Exit codes: 0 done, 1 the
// strategy is invalid, 2 usage, settings or I/O.
func replay(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var strategyPath string
	fs.Func("strategy", "strategy `file` (default $STRATEGY_PATH)", once(&strategyPath))
	dir := fs.String("snapshots", snapshotDir(), "`directory` that bot paper recorded to")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintf(stderr, "bot replay: %v\n", err)
		return code
	}
	if fs.NArg() > 0 {
		return fail(2, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	r, money, _, code, err := paperRunner(strategyPath, stderr)
	if err != nil {
		return fail(code, err)
	}
	var sum totals
	err = runner.Replay(context.Background(), r, stepsDir(*dir, money), money.InitialCapital, func(res runner.Result) {
		printEvents(stdout, res.Events)
		sum.add(res)
		if res.Err != nil {
			fmt.Fprintf(stdout, "step %s failed: %v\n", res.Start.Format(time.RFC3339), res.Err)
		}
	})
	if err != nil {
		return fail(2, err)
	}
	fmt.Fprintln(stdout, sum)
	return 0
}

// paperRunner sets up what bot paper and bot replay share: the strategy, its
// SHA-256 and the money settings. With an error comes the exit code.
func paperRunner(strategyPath string, log io.Writer) (runner.Runner, config.Paper, [32]byte, int, error) {
	var none runner.Runner
	strategyPath = cmp.Or(strategyPath, os.Getenv("STRATEGY_PATH"))
	if strategyPath == "" {
		return none, config.Paper{}, [32]byte{}, 2, errors.New("give --strategy or set STRATEGY_PATH")
	}
	money, err := config.PaperFromEnv(os.Getenv)
	if err != nil {
		return none, config.Paper{}, [32]byte{}, 2, err
	}
	s, sum, err := strategy.Load(strategyPath)
	var inv *strategy.InvalidError
	if errors.As(err, &inv) { // its reason names no values
		return none, config.Paper{}, sum, 1, fmt.Errorf("strategy file: %w", err)
	} else if err != nil {
		return none, config.Paper{}, sum, 2, err
	}
	if s.MinHistoryCandles > runner.Windows {
		return none, config.Paper{}, sum, 1, fmt.Errorf("the strategy needs more than the %d candles read at a boundary", runner.Windows)
	}
	return runner.Runner{
		Strategy: s,
		Rules:    paper.Rules{Leverage: money.Leverage, MarginFraction: money.MarginFraction, FeeRate: money.FeeRate},
		Settle:   paperSettle,
		Log:      log,
	}, money, sum, 0, nil
}

// stepsDir is where the steps of an account are recorded.
func stepsDir(snapshots string, money config.Paper) string {
	return filepath.Join(snapshots, "paper", money.AccountID)
}

// printEvents prints one line per event. The output shows directions and
// money: it is for the user only.
func printEvents(w io.Writer, events []paper.Events) {
	at := func(t time.Time) string { return t.Format(time.RFC3339) }
	for _, ev := range events {
		for _, f := range ev.Fundings {
			fmt.Fprintf(w, "%s  funding %v  wallet %v\n", at(f.At), f.Payment, f.Wallet)
		}
		if d := ev.Decision; d != nil && d.Reason != "" {
			fmt.Fprintf(w, "%s  no decision: %s\n", at(d.Boundary), d.Reason)
		} else if d != nil {
			fmt.Fprintf(w, "%s  direction %+d\n", at(d.Boundary), d.Direction)
		}
		for _, f := range ev.Fills {
			fmt.Fprintf(w, "%s  %s %+d x %v at %v  pnl %v  fee %v  wallet %v\n", at(f.At), f.Action, f.Direction, f.Quantity, f.Price, f.PnL, f.Fee, f.Wallet)
		}
		if ev.TooSmall {
			fmt.Fprintln(w, "  not opened: the wallet cannot pay for the smallest order")
		}
		if v := ev.Valuation; v != nil {
			fmt.Fprintf(w, "%s  mark %v  equity %v\n", at(v.At), v.Price, v.Wallet+v.Unrealized)
		}
	}
}

// totals sums up a replay.
type totals struct {
	steps, failed, opened, liquidated int
	pnl, fees, funding                float64
	last                              runner.Result
	mark                              float64
}

func (t *totals) add(res runner.Result) {
	t.steps++
	t.last = res
	if res.Err != nil {
		t.failed++
	}
	for _, ev := range res.Events {
		for _, f := range ev.Fills {
			switch f.Action {
			case paper.Opened:
				t.opened++
			case paper.Liquidated:
				t.liquidated++
			}
			t.pnl += f.PnL
			t.fees += f.Fee
		}
		for _, f := range ev.Fundings {
			t.funding += f.Payment
		}
		if ev.Valuation != nil {
			t.mark = ev.Valuation.Price
		}
	}
}

func (t totals) String() string {
	return fmt.Sprintf("steps %d (%d failed)  trades %d  liquidations %d  pnl %v  fees %v  funding paid %v  wallet %v  equity %v",
		t.steps, t.failed, t.opened, t.liquidated, t.pnl, t.fees, t.funding, t.last.State.Wallet, t.last.State.Value(t.mark))
}
