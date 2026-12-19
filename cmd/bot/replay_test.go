package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/runner"
)

// paperEnv sets dummy money settings.
func paperEnv(t *testing.T) {
	t.Helper()
	for name, value := range map[string]string{
		"STRATEGY_PATH": "", "PAPER_ACCOUNT_ID": "dummy", "PAPER_INITIAL_CAPITAL": "1000",
		"PAPER_LEVERAGE": "2", "PAPER_MARGIN_FRACTION": "", "PAPER_FEE_RATE": "",
	} {
		t.Setenv(name, value)
	}
}

func TestReplayUsage(t *testing.T) {
	paperEnv(t)
	tests := []struct {
		name   string
		args   []string
		want   int
		stderr string
	}{
		{"help", []string{"--help"}, 0, "-snapshots"},
		{"extra argument", []string{"now"}, 2, "unexpected argument"},
		{"no strategy", nil, 2, "STRATEGY_PATH"},
		{"start hour off the 4h grid", []string{"--strategy", writeTemp(t, "s.json", strings.NewReplacer(`"candle_start_hour_utc": 16`, `"candle_start_hour_utc": 17`, `[4, 16]`, `[5, 17]`).Replace(read(t, mainStrategy)))}, 1, "cannot be built"},
		{"no such file", []string{"--strategy", "/nope.json"}, 2, "no such file"},
		{"invalid strategy", []string{"--strategy", writeTemp(t, "s.json", "{}")}, 1, "invalid_strategy"},
		{"nothing recorded", []string{"--strategy", mainStrategy}, 2, "no such file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := append([]string{"replay", "--snapshots", t.TempDir()}, tt.args...)
			if got := run(args, &stdout, &stderr); got != tt.want || !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("exit code = %d, want %d; stderr: %s", got, tt.want, &stderr)
			}
		})
	}
}

func TestPrintEventsAndTotals(t *testing.T) {
	at := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	events := []paper.Events{
		{Decision: &paper.Decision{Boundary: at.Add(-12 * time.Hour), Reason: "gap"}},
		{
			Fundings:  []paper.FundingEvent{{At: at, Payment: 1.5, Wallet: 98.5}},
			Fills:     []paper.Fill{{Action: paper.Liquidated, At: at, Direction: 1, Quantity: 2, Price: 80, PnL: -40, Fee: 1, Wallet: 57.5}},
			Valuation: &paper.Valuation{Mark: paper.Mark{Price: 81, At: at}, Wallet: 57.5},
		},
		{Decision: &paper.Decision{Boundary: at, Direction: -1}, Fills: []paper.Fill{{Action: paper.Opened, At: at, Direction: -1, Quantity: 1, Price: 81, Fee: 0.5, Wallet: 57}}},
		{Decision: &paper.Decision{Boundary: at, Direction: 1}, TooSmall: true},
	}
	var out bytes.Buffer
	printEvents(&out, events)
	want := `2026-01-01T16:00:00Z  no decision: gap
2026-01-02T04:00:00Z  funding 1.5  wallet 98.5
2026-01-02T04:00:00Z  liquidation +1 x 2 at 80  pnl -40  fee 1  wallet 57.5
2026-01-02T04:00:00Z  mark 81  equity 57.5
2026-01-02T04:00:00Z  direction -1
2026-01-02T04:00:00Z  open -1 x 1 at 81  pnl 0  fee 0.5  wallet 57
2026-01-02T04:00:00Z  direction +1
  not opened: the wallet cannot pay for the smallest order
`
	if out.String() != want {
		t.Errorf("got\n%swant\n%s", &out, want)
	}
	var sum totals
	sum.add(runner.Result{Events: events, State: paper.State{Account: paper.Account{Wallet: 57, Position: paper.Position{Direction: -1, Quantity: 1, Entry: 82}}}})
	if got, want := sum.String(), "steps 1 (0 failed)  trades 1  liquidations 1  pnl -40  fees 1.5  funding paid 1.5  wallet 57  equity 58"; got != want {
		t.Errorf("totals = %q, want %q", got, want)
	}
}
