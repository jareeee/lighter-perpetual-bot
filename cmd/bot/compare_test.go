package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

func TestCompare(t *testing.T) {
	b := func(n int) time.Time { return time.Date(2026, 1, 2, 4+12*n, 0, 0, 0, time.UTC) }
	decision := func(n, direction int, closed float64) *paper.Decision {
		return &paper.Decision{Boundary: b(n), Direction: direction, Close: closed, Price: 100, At: b(n).Add(10 * time.Second)}
	}
	missed := &paper.Decision{Reason: "missed"}
	same := func(n int) live.Pair {
		return live.Pair{Boundary: b(n), Paper: decision(n, 1, 99), Live: decision(n, 1, 99), Trades: []live.Trade{
			{Buy: true, Fill: live.Fill{At: b(n).Add(14 * time.Second), Size: 100, Price: 1001}}}}
	}
	tests := []struct {
		name   string
		args   []string
		pairs  []live.Pair
		err    error
		want   int
		stdout string
		stderr string
	}{
		{"every verdict", nil, []live.Pair{
			{Boundary: b(0), Paper: decision(0, 1, 99), Live: decision(0, -1, 99)},
			{Boundary: b(1), Paper: decision(1, 1, 99), Live: decision(1, 1, 98)},
			{Boundary: b(2), Paper: decision(2, 1, 99), Live: decision(2, 1, 99), OtherStrategy: true},
			{Boundary: b(3), Paper: decision(3, 0, 99), Live: missed},
			{Boundary: b(4), Paper: missed, Live: missed},
			{Boundary: b(5), Paper: decision(5, 1, 99)},
			same(6), same(7),
		}, nil, 1, `2026-01-02T04:00:00Z  DIFFERS  paper +1  live -1
2026-01-02T16:00:00Z  DIFFERS  paper +1  live +1  another settled close
2026-01-03T04:00:00Z  DIFFERS  paper +1  live +1  another strategy file
2026-01-03T16:00:00Z  DIFFERS  paper +0  live missed
2026-01-04T04:00:00Z  neither  paper missed  live missed
2026-01-04T16:00:00Z  missing  paper +1  live -
2026-01-05T04:00:00Z  same     paper +1  live +1  fills 1  cost 10.00 bp  done after 4s
2026-01-05T16:00:00Z  same     paper +1  live +1  fills 1  cost 10.00 bp  done after 4s
boundaries 8  same 2  differ 4  missing 1  neither decided 1
the same in a row, up to the newest: 2
cost against the price at the decision: 10.00 bp one way, over 2 fills
`, ""},
		{"all the same", nil, []live.Pair{same(0)}, nil, 0, "boundaries 1  same 1  differ 0  missing 0", ""},
		{"nothing yet", []string{"--paper", "p", "--account", "s"}, nil, nil, 0, "p and s have no boundary in common yet\n", ""},
		{"no account", nil, nil, errors.New("no account"), 2, "", "bot compare: no account\n"},
		{"extra argument", []string{"now"}, nil, nil, 2, "", "unexpected argument"},
		{"help", []string{"--help"}, nil, nil, 0, "", "-paper"},
	}
	old := loadPairs
	t.Cleanup(func() { loadPairs = old })
	t.Setenv("DATABASE_URL", "postgres://dummy")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loadPairs = func(context.Context, string, string, string) ([]live.Pair, int, int, error) {
				return tt.pairs, 2, 1, tt.err
			}
			var stdout, stderr bytes.Buffer
			if got := run(append([]string{"compare"}, tt.args...), &stdout, &stderr); got != tt.want {
				t.Errorf("exit code = %d, want %d", got, tt.want)
			}
			if !strings.Contains(stdout.String(), tt.stdout) || !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("stdout:\n%s\nstderr: %s", &stdout, &stderr)
			}
		})
	}
	t.Setenv("DATABASE_URL", "")
	if got := run([]string{"compare"}, &bytes.Buffer{}, &bytes.Buffer{}); got != 2 {
		t.Errorf("without a database: exit code %d, want 2", got)
	}
}
