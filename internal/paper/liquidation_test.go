package paper

import (
	"math"
	"testing"
	"time"
)

// levered has 10 units at 100 on a wallet of 240. With a maintenance margin
// of 5%, a long is liquidated at (100-24)/0.95 = 80 and a short at
// (100+24)/1.05 = 118.095...
func levered(direction int) Account {
	return Account{Wallet: 240, Position: Position{Direction: direction, Quantity: 10, Entry: 100, OpenedAt: t0}}
}

func TestLiquidationPrice(t *testing.T) {
	tests := []struct {
		name string
		a    Account
		want float64
	}{
		{"long", levered(1), 80},
		{"short", levered(-1), 124 / 1.05},
		{"no position", Account{Wallet: 240}, 0},
		{"a long the wallet covers down to 0", Account{Wallet: 2000, Position: levered(1).Position}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.a.LiquidationPrice(rules())
			if !near(got, tt.want) {
				t.Fatalf("LiquidationPrice = %v, want %v", got, tt.want)
			}
			// By definition, the value there is the maintenance margin.
			if got > 0 && !near(tt.a.Value(got), 10*got*0.05) {
				t.Errorf("value at %v is %v, want the maintenance margin %v", got, tt.a.Value(got), 10*got*0.05)
			}
		})
	}
}

func TestLiquidate(t *testing.T) {
	short := 124 / 1.05
	tests := []struct {
		name      string
		a         Account
		low, high float64
		price     float64 // 0 means not liquidated
	}{
		{"long, low reaches it", levered(1), 79.99, 101, 80},
		{"long, low just above", levered(1), 80.01, 101, 0},
		{"long, high is harmless", levered(1), 99, 1000, 0},
		{"long, whole range below", levered(1), 60, 70, 80},
		{"long, a single mark", levered(1), 79, 79, 80},
		{"short, high reaches it", levered(-1), 99, 118.1, short},
		{"short, high just below", levered(-1), 99, 118.09, 0},
		{"short, low is harmless", levered(-1), 1, 101, 0},
		{"no position", Account{Wallet: 240}, 0.01, 1000, 0},
		{"a long that cannot be liquidated", Account{Wallet: 2000, Position: levered(1).Position}, 0.01, 101, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at := t0.Add(time.Hour)
			got, fill, done := tt.a.Liquidate(rules(), tt.low, tt.high, at)
			if tt.price == 0 {
				if done || got != tt.a || fill != (Fill{}) {
					t.Errorf("got %+v, %+v, %v; want no liquidation", got, fill, done)
				}
				return
			}
			// What is left is the maintenance margin (5%) less the fee (1%).
			left, fee := 10*tt.price*0.04, 10*tt.price*0.01
			if !done || got.Position != (Position{}) || !near(got.Wallet, left) {
				t.Errorf("got %+v, %v; want no position and wallet %v", got, done, left)
			}
			if fill.Action != Liquidated || !fill.At.Equal(at) || fill.Direction != tt.a.Position.Direction || fill.Quantity != 10 ||
				!near(fill.Price, tt.price) || !near(fill.Fee, fee) || !near(fill.PnL, -math.Abs(tt.price-100)*10) || fill.Wallet != got.Wallet {
				t.Errorf("fill = %+v", fill)
			}
		})
	}
}

func TestLiquidateAtThePriceItself(t *testing.T) {
	for _, direction := range []int{1, -1} {
		a := levered(direction)
		price := a.LiquidationPrice(rules())
		if _, _, done := a.Liquidate(rules(), price, price, t0); !done {
			t.Errorf("direction %d: not liquidated at exactly %v", direction, price)
		}
	}
}
