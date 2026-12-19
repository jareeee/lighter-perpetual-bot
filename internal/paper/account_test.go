package paper

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

var t0 = time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)

// rules are dummy numbers: half the wallet at 2x, 0.1% fee.
func rules() Rules {
	return Rules{Leverage: 2, MarginFraction: 0.5, FeeRate: 0.001, Market: lighter.Specs{
		MinInitialMargin: 0.1, MaintenanceMargin: 0.05, LiquidationFee: 0.01, SizeDecimals: 2, MinBase: 0.05, MinQuote: 10,
	}}
}

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9 }

func TestRoundTrip(t *testing.T) {
	// 1000 x 0.5 x 2 / 100 = 10 units. Open fee 1, close fee 0.001 x 10 x 110.
	tests := []struct {
		name            string
		direction       int
		fee, exit       float64
		pnl, openWallet float64
		closeFee, want  float64
	}{
		{"long gains", 1, 0.001, 110, 100, 999, 1.1, 1097.9},
		{"short loses", -1, 0.001, 110, -100, 999, 1.1, 897.9},
		{"long loses, no fee", 1, 0, 90, -100, 1000, 0, 900},
		{"short gains, no fee", -1, 0, 90, 100, 1000, 0, 1100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := rules()
			r.FeeRate = tt.fee
			a, open, err := Account{Wallet: 1000}.Open(r, tt.direction, 100, t0)
			if err != nil {
				t.Fatal(err)
			}
			if want := (Position{Direction: tt.direction, Quantity: 10, Entry: 100, OpenedAt: t0}); a.Position != want || !near(a.Wallet, tt.openWallet) {
				t.Errorf("after the open: %+v, want %+v and wallet %v", a, want, tt.openWallet)
			}
			if want := (Fill{Opened, t0, t0, tt.direction, 10, 100, 0, 1000 - tt.openWallet, a.Wallet}); open != want {
				t.Errorf("open fill = %+v, want %+v", open, want)
			}
			if got := a.Value(tt.exit); !near(got, tt.openWallet+tt.pnl) {
				t.Errorf("value at the exit price = %v, want %v", got, tt.openWallet+tt.pnl)
			}
			t1 := t0.Add(12 * time.Hour)
			a, closed, err := a.Close(r, tt.exit, t1)
			if err != nil {
				t.Fatal(err)
			}
			if a.Position != (Position{}) || !near(a.Wallet, tt.want) {
				t.Errorf("after the close: %+v, want no position and wallet %v", a, tt.want)
			}
			if closed.Action != Closed || !closed.At.Equal(t1) || closed.Direction != tt.direction || closed.Quantity != 10 ||
				closed.Price != tt.exit || !near(closed.PnL, tt.pnl) || !near(closed.Fee, tt.closeFee) || closed.Wallet != a.Wallet {
				t.Errorf("close fill = %+v", closed)
			}
		})
	}
}

func TestQuantity(t *testing.T) {
	tests := []struct {
		name                    string
		wallet, price, leverage float64
		want                    float64 // 0 means ErrTooSmall
	}{
		{"rounds down to the step", 1000, 300, 2, 3.33},
		{"a whole number of steps stays whole", 1.1 * 3, 1.1, 20, 15}, // 2.9999999999999996 x 5
		{"leverage above the market's maximum", 1000, 100, 50, 50},
		{"exactly the minimum quote", 10, 100, 2, 0.1},
		{"under the minimum quote", 9.9, 100, 2, 0},
		{"under the minimum base", 1000, 25000, 2, 0}, // 0.04, worth 1000
		{"empty wallet", 0, 100, 2, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := rules()
			r.Leverage = tt.leverage
			got, err := r.Quantity(tt.wallet, tt.price)
			if got != tt.want || errors.Is(err, ErrTooSmall) != (tt.want == 0) {
				t.Errorf("Quantity = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
	// Without minimums, an empty wallet still opens nothing.
	r := rules()
	r.Market.MinBase, r.Market.MinQuote = 0, 0
	if got, err := r.Quantity(0, 100); !errors.Is(err, ErrTooSmall) {
		t.Errorf("Quantity of an empty wallet = %v, %v; want ErrTooSmall", got, err)
	}
}

func TestQuantityAtTheExactMinimum(t *testing.T) {
	// 0.0024 x 1250 is 3, but 2.9999999999999996 in floating point.
	r := rules()
	r.Leverage, r.MarginFraction = 1, 1
	r.Market.SizeDecimals, r.Market.MinBase, r.Market.MinQuote = 4, 0, 3
	if got, err := r.Quantity(3, 1250); got != 0.0024 || err != nil {
		t.Errorf("Quantity = %v, %v; want 0.0024", got, err)
	}
}

func TestQuantityIsFinite(t *testing.T) {
	for _, wallet := range []float64{math.NaN(), math.Inf(1), 1e308} {
		if got, err := rules().Quantity(wallet, 1e-3); err == nil || errors.Is(err, ErrTooSmall) {
			t.Errorf("Quantity of a wallet of %v = %v, %v; want an error other than ErrTooSmall", wallet, got, err)
		}
	}
}

func TestNoGainIsNotNegativeZero(t *testing.T) {
	for _, direction := range []int{-1, 0, 1} {
		if got := (Position{Direction: direction, Quantity: 10, Entry: 100}).PnL(100); got != 0 || math.Signbit(got) {
			t.Errorf("direction %d: PnL = %v, want 0", direction, got)
		}
	}
}

func TestWalletStopsAtZero(t *testing.T) {
	r := rules()
	r.Leverage, r.MarginFraction = 10, 1
	a, _, err := Account{Wallet: 1000}.Open(r, 1, 100, t0)
	if err != nil {
		t.Fatal(err)
	}
	if a, _, err = a.Close(r, 50, t0); err != nil || a.Wallet != 0 {
		t.Errorf("after losing more than the wallet: %+v, %v; want wallet 0", a, err)
	}
}

func TestRefusals(t *testing.T) {
	flat := Account{Wallet: 1000}
	long, _, err := flat.Open(rules(), 1, 100, t0)
	if err != nil {
		t.Fatal(err)
	}
	open := func(a Account, direction int, price float64) func() (Account, Fill, error) {
		return func() (Account, Fill, error) { return a.Open(rules(), direction, price, t0) }
	}
	closing := func(a Account, price float64) func() (Account, Fill, error) {
		return func() (Account, Fill, error) { return a.Close(rules(), price, t0) }
	}
	tests := []struct {
		name  string
		start Account
		do    func() (Account, Fill, error)
	}{
		{"open flat", flat, open(flat, 0, 100)},
		{"open direction 2", flat, open(flat, 2, 100)},
		{"open twice", long, open(long, 1, 100)},
		{"open at 0", flat, open(flat, 1, 0)},
		{"open at NaN", flat, open(flat, 1, math.NaN())},
		{"open at infinity", flat, open(flat, 1, math.Inf(1))},
		{"open too small", Account{Wallet: 1}, open(Account{Wallet: 1}, 1, 100)},
		{"close nothing", flat, closing(flat, 100)},
		{"close at 0", long, closing(long, 0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if a, fill, err := tt.do(); err == nil || a != tt.start || fill != (Fill{}) {
				t.Errorf("got %+v, %+v, %v; want an error and the account unchanged", a, fill, err)
			}
		})
	}
}
