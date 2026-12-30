// Command bot is the lighter-perpetual-bot command line.
package main

import (
	"fmt"
	"io"
	"os"
)

const usage = `Usage: bot <command> [flags]

Commands:
  verify  Check a strategy file against parity fixtures.
          bot verify [--strategy FILE] [--fixture FILE] [--invalid-fixture FILE] [--show-values]
          --strategy defaults to $STRATEGY_PATH. --show-values prints the
          (secret) values of failing cases.
  fetch   Get the 12H candles for a boundary from Lighter and run the
          strategy's input checks on them. Prints no prediction or direction.
          bot fetch [--wait] [--strategy FILE] [--snapshots DIR]
          It takes the newest boundary. With --wait it waits for the next one.
  paper   Trade the strategy on paper, with Lighter's live prices and no orders.
          Runs until interrupted and keeps the account in $DATABASE_URL.
          bot paper [--strategy FILE] [--snapshots DIR]
          The PAPER_* variables have the money settings (see .env.example).
  shadow  Trade like bot live, but on a virtual account: the orders fill against
          Lighter's real order book and none is sent. Needs no key.
          bot shadow [--strategy FILE] [--snapshots DIR]
          The LIVE_* and SHADOW_* variables have the money settings.
  compare List the decisions of paper next to those of shadow, and what the
          fills cost against the price at the decision.
          bot compare [--paper ID] [--account ID]
  replay  Run the paper engine again on the responses that bot paper recorded,
          without the network, print its trades and check them.
          bot replay [--strategy FILE] [--snapshots DIR] [--account ID]
  probe-settle
          Measure how long Lighter's 4h candle keeps changing after it ends.
          bot probe-settle [--boundaries 6] [--snapshots data/snapshots]
  help    Show this help.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches a subcommand and returns the process exit code:
// 0 on success, 1 on a failed check or run, 2 on a usage, I/O, fixture or hash
// error.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "verify":
		return verify(args[1:], stdout, stderr)
	case "fetch":
		return fetch(args[1:], stdout, stderr)
	case "paper":
		return paperTrade(args[1:], stdout, stderr)
	case "shadow":
		return shadowTrade(args[1:], stdout, stderr)
	case "compare":
		return compare(args[1:], stdout, stderr)
	case "replay":
		return replay(args[1:], stdout, stderr)
	case "probe-settle":
		return probeSettle(args[1:], stdout, stderr)
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "bot: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
