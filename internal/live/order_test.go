package live

import (
	"math"
	"testing"
)

var quote = Quote{Ask: 100.2, Bid: 100.1}

// With 1% slippage a buy goes up to 1002 * 1.01 = 1012.02 ticks and a sale
// down to 1001 * 0.99 = 990.99, both rounded towards the best price.
func TestNext(t *testing.T) {
	tests := []struct {
		name             string
		target, position int64
		want             Order
		reason           Reason
	}{
		{"open a long", 1000, 0, Order{true, 1000, 1012, false}, ""},
		{"open a short", -1000, 0, Order{false, 1000, 991, false}, ""},
		{"grow a long", 1000, 800, Order{true, 200, 1012, false}, ""},
		{"grow a short", -1000, -800, Order{false, 200, 991, false}, ""},
		{"shrink a long", 800, 1000, Order{false, 200, 991, true}, ""},
		{"shrink a short", -800, -1000, Order{true, 200, 1012, true}, ""},
		{"flip to short closes first", -800, 1000, Order{false, 1000, 991, true}, ""},
		{"flip to long closes first", 800, -1000, Order{true, 1000, 1012, true}, ""},
		{"close a long", 0, 1000, Order{false, 1000, 991, true}, ""},
		{"close a short", 0, -1000, Order{true, 1000, 1012, true}, ""},
		{"on target", -1000, -1000, Order{}, ReasonOnTarget},
		{"flat already", 0, 0, Order{}, ReasonOnTarget},
		{"under the smallest size", 1004, 1000, Order{}, ReasonTooSmall},
		{"under the smallest value", 1009, 1000, Order{}, ReasonTooSmall}, // 0.09 * 100.2 = 9.018
		{"at the smallest value", 1010, 1000, Order{true, 10, 1012, false}, ""},
		{"too small at the worst price", 990, 1000, Order{}, ReasonTooSmall}, // 0.10 * 99.1 = 9.91
		{"close the smallest position", 0, 1, Order{false, 1, 991, true}, ""},
		{"flip the smallest position", 1000, -1, Order{true, 1, 1012, true}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reason, err := Next(tt.target, tt.position, quote, 0.01, market)
			if err != nil || got != tt.want || reason != tt.reason {
				t.Errorf("Next = %+v, %q, %v; want %+v, %q", got, reason, err, tt.want, tt.reason)
			}
		})
	}
}

func TestNextPrice(t *testing.T) {
	tests := []struct {
		target   int64
		q        Quote
		slippage float64
		want     int64 // 0 is no quote
	}{
		{1000, quote, 0, 1002},
		{-1000, quote, 0, 1001},
		{1000, quote, 0.0001, 1002}, // less than a tick
		{-1000, quote, 0.0001, 1001},
		{1000, quote, 0.5, 1503},
		{-1000, quote, 0.5, 501},
		{1000, Quote{Ask: 110}, 0.1, 1210}, // 1100 * 1.1 is a hair above in floats
		{-1000, Quote{Bid: 0.1}, 0.99, 1},
		{1000, Quote{Bid: 100.1}, 0.01, 0},
		{-1000, Quote{Ask: 100.2}, 0.01, 0},
	}
	for _, tt := range tests {
		m := market
		m.MinQuote = 0
		got, reason, err := Next(tt.target, 0, tt.q, tt.slippage, m)
		if err != nil || got.Price != tt.want || (reason == ReasonNoQuote) != (tt.want == 0) {
			t.Errorf("%d at %+v with %v: got %+v, %q, %v; want the price %d", tt.target, tt.q, tt.slippage, got, reason, err, tt.want)
		}
	}
}

func TestNextFails(t *testing.T) {
	for _, slippage := range []float64{-0.01, 1, math.NaN()} {
		if got, _, err := Next(1000, 0, quote, slippage, market); err == nil {
			t.Errorf("slippage %v gives %+v, want an error", slippage, got)
		}
	}
	for _, ask := range []float64{100.25, -1, math.NaN(), math.Inf(1)} {
		if got, _, err := Next(1000, 0, Quote{Ask: ask, Bid: 1}, 0.01, market); err == nil {
			t.Errorf("a best ask of %v gives %+v, want an error", ask, got)
		}
	}
}

// From any position to any target: no order passes 0 or the target, only a
// reduce-only order makes the position smaller, and two fills are enough.
func TestNextGetsThere(t *testing.T) {
	size := func(v int64) int64 { return max(v, -v) }
	for from := int64(-30); from <= 30; from++ {
		for target := int64(-30); target <= 30; target++ {
			position := from
			for fills := 0; ; fills++ {
				o, reason, err := Next(target, position, quote, 0.01, market)
				if err != nil || fills > 2 {
					t.Fatalf("%d to %d: at %d after %d fills, %v", from, target, position, fills, err)
				}
				if reason == ReasonTooSmall && size(target-position) <= 10 && target != 0 {
					break
				} else if reason != "" {
					if reason != ReasonOnTarget || position != target {
						t.Fatalf("%d to %d: stopped at %d, %q", from, target, position, reason)
					}
					break
				}
				next := position - o.Size
				if o.Buy {
					next = position + o.Size
				}
				if position > 0 && next < 0 || position < 0 && next > 0 || size(target-next) >= size(target-position) ||
					o.ReduceOnly != (size(next) < size(position)) {
					t.Fatalf("%d to %d: %+v at %d", from, target, o, position)
				}
				position = next
			}
		}
	}
}
