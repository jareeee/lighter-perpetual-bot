package live

import (
	"math"
	"testing"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

var (
	market = lighter.Specs{MinInitialMargin: 0.1, MaintenanceMargin: 0.05, SizeDecimals: 2, PriceDecimals: 1, MinBase: 0.05, MinQuote: 10}
	limits = Limits{Leverage: 2, MarginFraction: 0.5, MaxPosition: 5000, MinEquity: 100}
)

func TestTarget(t *testing.T) {
	with := func(edit func(*Limits)) Limits { l := limits; edit(&l); return l }
	tests := []struct {
		name          string
		l             Limits
		direction     int
		equity, price float64
		want          int64
		reason        Reason
	}{
		{"long", limits, 1, 1000, 100, 1000, ""}, // 1000 * 0.5 * 2 / 100 = 10.00
		{"short", limits, -1, 1000, 100, -1000, ""},
		{"rounded down", limits, 1, 1000, 300, 333, ""},
		{"short rounded down", limits, -1, 1000, 300, -333, ""},
		{"at the largest position", limits, 1, 5000, 100, 5000, ""},
		{"over the largest position", limits, 1, 10000, 100, 5000, ""},
		{"short over the largest position", limits, -1, 10000, 300, -1666, ""},
		{"largest position at the minimum order", with(func(l *Limits) { l.MaxPosition = 10 }), 1, 1000, 100, 10, ""},
		{"largest position under the minimum order", with(func(l *Limits) { l.MaxPosition = 9 }), 1, 1000, 100, 0, ReasonTooSmall},
		{"largest position under one step", with(func(l *Limits) { l.MaxPosition = 0.5 }), 1, 1000, 100, 0, ReasonTooSmall},
		{"just above the lowest equity", limits, 1, 100.5, 100, 100, ""},
		{"at the lowest equity", limits, 1, 100, 100, 0, ReasonLowEquity},
		{"in debt", limits, -1, -5, 100, 0, ReasonLowEquity},
		{"too small", with(func(l *Limits) { l.MinEquity = 0 }), 1, 4, 100, 0, ReasonTooSmall},
		{"at the market's highest leverage", with(func(l *Limits) { l.Leverage = 10 }), 1, 1000, 100, 5000, ""},
		{"flat", limits, 0, 1000, 100, 0, ""},
		{"flat without numbers", Limits{}, 0, math.NaN(), 0, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reason, err := Target(tt.l, market, tt.direction, tt.equity, tt.price)
			if err != nil || got != tt.want || reason != tt.reason {
				t.Errorf("Target = %d, %q, %v; want %d, %q", got, reason, err, tt.want, tt.reason)
			}
		})
	}
}

func TestTargetFails(t *testing.T) {
	tests := []struct {
		name          string
		edit          func(*Limits)
		direction     int
		equity, price float64
	}{
		{"direction", nil, 2, 1000, 100},
		{"equity", nil, 1, math.NaN(), 100},
		{"infinite equity", nil, 1, math.Inf(1), 100},
		{"no price", nil, 1, 1000, 0},
		{"price", nil, 1, 1000, math.NaN()},
		{"leverage above the market's", func(l *Limits) { l.Leverage = 10.1 }, 1, 1000, 100},
		{"no leverage", func(l *Limits) { l.Leverage = 0 }, 1, 1000, 100},
		{"no margin fraction", func(l *Limits) { l.MarginFraction = 0 }, 1, 1000, 100},
		{"margin fraction above 1", func(l *Limits) { l.MarginFraction = 1.1 }, 1, 1000, 100},
		{"no largest position", func(l *Limits) { l.MaxPosition = 0 }, 1, 1000, 100},
		{"lowest equity", func(l *Limits) { l.MinEquity = math.NaN() }, 1, 1000, 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := limits
			if tt.edit != nil {
				tt.edit(&l)
			}
			if got, reason, err := Target(l, market, tt.direction, tt.equity, tt.price); err == nil || got != 0 {
				t.Errorf("Target = %d, %q, %v; want an error", got, reason, err)
			}
		})
	}
}

// Within the limits, the size is the one that paper opens with.
func TestTargetIsThePaperSize(t *testing.T) {
	rules := paper.Rules{Leverage: limits.Leverage, MarginFraction: limits.MarginFraction, Market: market}
	for equity := 101.0; equity < 5000; equity += 37.7 {
		for _, price := range []float64{33.3, 100, 1234.5} {
			quantity, err := rules.Quantity(equity, price)
			if err != nil {
				t.Fatal(err)
			}
			got, _, err := Target(limits, market, 1, equity, price)
			if err != nil || float64(got)/100 != quantity {
				t.Errorf("equity %v at %v: %d steps, %v; paper has %v", equity, price, got, err, quantity)
			}
		}
	}
}

func TestSteps(t *testing.T) {
	for size, want := range map[float64]int64{0: 0, 0.07: 7, -0.29: -29, 70.13: 7013, -1e9: -1e11} {
		if got, err := Steps(size, market); err != nil || got != want {
			t.Errorf("Steps(%v) = %d, %v; want %d", size, got, err, want)
		}
	}
	for _, size := range []float64{0.005, 1.234, math.NaN(), math.Inf(-1), 1e18} {
		if got, err := Steps(size, market); err == nil {
			t.Errorf("Steps(%v) = %d, want an error", size, got)
		}
	}
}
