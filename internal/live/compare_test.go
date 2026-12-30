package live

import (
	"math"
	"testing"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

func TestVerdict(t *testing.T) {
	long := &paper.Decision{Direction: 1, Close: 100, Price: 100}
	tests := []struct {
		name string
		pair Pair
		want Verdict
	}{
		{"same", Pair{Paper: long, Live: &paper.Decision{Direction: 1, Close: 100, Price: 101}}, Same},
		{"another direction", Pair{Paper: long, Live: &paper.Decision{Direction: -1, Close: 100}}, Differs},
		{"flat against long", Pair{Paper: long, Live: &paper.Decision{Close: 100}}, Differs},
		{"another close", Pair{Paper: long, Live: &paper.Decision{Direction: 1, Close: 100.5}}, Differs},
		{"another strategy", Pair{Paper: long, Live: long, OtherStrategy: true}, Differs},
		{"only one decided", Pair{Paper: long, Live: &paper.Decision{Reason: "missed"}}, Differs},
		{"neither decided", Pair{Paper: &paper.Decision{Reason: "gap"}, Live: &paper.Decision{Reason: "missed"}}, Neither},
		{"nothing stored", Pair{Paper: long}, Unpaired},
	}
	for _, tt := range tests {
		if got := tt.pair.Verdict(); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestCost(t *testing.T) {
	p := Pair{Live: &paper.Decision{Direction: -1, Price: 100}, Trades: []Trade{
		{Fill: Fill{Size: 200, Price: 999}},                       // sells 2 at 99.9: 0.2 worse
		{Fill: Fill{Size: 100, Price: 1002, Fee: 0.1}},            // sells 1 at 100.2: 0.2 better, and a fee of 0.1
		{Buy: true, Fill: Fill{Size: 100, Price: 1003, Fee: 0.1}}, // buys 1 at 100.3: 0.3 worse, and a fee of 0.1
	}}
	c := p.Cost(2, 1)
	if c.Fills != 3 || math.Abs(c.Paid-0.5) > 1e-9 || c.Value != 400 || math.Abs(c.BasisPoints()-12.5) > 1e-7 {
		t.Errorf("Cost = %+v, %v bp; want 3 fills, 0.5 of 400, 12.5 bp", c, c.BasisPoints())
	}
	if c := (Pair{Live: &paper.Decision{Reason: "missed"}}).Cost(2, 1); c != (Cost{}) || c.BasisPoints() != 0 {
		t.Errorf("without a decision: %+v", c)
	}
}
