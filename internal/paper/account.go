// Package paper is the paper engine's bookkeeping: what a wallet and its one
// position are worth, and what opening and closing do to them. It does no
// I/O and reads no clock, so the same inputs always give the same numbers.
package paper

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// ErrTooSmall means the wallet cannot pay for the market's smallest order.
var ErrTooSmall = errors.New("paper: the order is below the market's minimum")

// Rules is what decides the size and cost of a trade: the bot's money
// settings and the market's own rules.
type Rules struct {
	Leverage       float64
	MarginFraction float64 // the share of the wallet used as margin
	FeeRate        float64 // of the notional, on the open and on the close
	Market         lighter.Specs
}

// Position is an open position. The zero value is no position.
type Position struct {
	Direction int // +1 long, -1 short, 0 none
	Quantity  float64
	Entry     float64
	OpenedAt  time.Time
}

// Account is one wallet with at most one position, in cross margin: the
// whole wallet stands behind the position.
type Account struct {
	Wallet   float64 // realized only
	Position Position
}

// Action is what a fill did.
type Action string

// The actions of a fill.
const (
	Opened Action = "open"
	Closed Action = "close"
)

// Fill is one paper trade.
type Fill struct {
	Action    Action
	At        time.Time
	OpenedAt  time.Time // which position
	Direction int       // of the position, not of the order
	Quantity  float64
	Price     float64
	PnL       float64 // from the price alone, before fees; 0 on an open
	Fee       float64
	Wallet    float64 // after the fill
}

// PnL is what the position has gained at price, before fees and funding.
func (p Position) PnL(price float64) float64 {
	switch { // not a multiplication by Direction, which can give -0
	case p.Direction > 0:
		return p.Quantity * (price - p.Entry)
	case p.Direction < 0:
		return p.Quantity * (p.Entry - price)
	}
	return 0
}

// Value is the wallet plus the position's gain at price.
func (a Account) Value(price float64) float64 {
	return a.Wallet + float64(a.Position.PnL(price))
}

// Quantity is the size of a new position: the margin times the leverage,
// rounded down to the market's size step. Leverage above the market's
// maximum counts as that maximum. It is ErrTooSmall under the market's
// minimum order.
func (r Rules) Quantity(wallet, price float64) (float64, error) {
	leverage := math.Min(r.Leverage, 1/r.Market.MinInitialMargin)
	steps := wallet * r.MarginFraction * leverage / price * math.Pow10(r.Market.SizeDecimals)
	// Dividing can leave a whole number of steps a hair short of it.
	steps = math.Floor(steps * (1 + 1e-12))
	// Dividing by a power of ten, rather than multiplying by the step,
	// gives the float nearest to the decimal size.
	quantity := steps / math.Pow10(r.Market.SizeDecimals)
	if math.IsNaN(quantity) || math.IsInf(quantity, 0) {
		return 0, errors.New("paper: the size is not a finite number")
	}
	// The product can also fall a hair short of the exact minimum.
	if quantity <= 0 || quantity < r.Market.MinBase || quantity*price*(1+1e-12) < r.Market.MinQuote {
		return 0, ErrTooSmall
	}
	return quantity, nil
}

// Open opens a position at price. The fee comes off the wallet and is not
// reserved when sizing, as in the Python paper trader.
func (a Account) Open(r Rules, direction int, price float64, at time.Time) (Account, Fill, error) {
	if direction != 1 && direction != -1 {
		return a, Fill{}, fmt.Errorf("paper: cannot open direction %d", direction)
	}
	if a.Position.Direction != 0 {
		return a, Fill{}, errors.New("paper: a position is already open")
	}
	if err := checkPrice(price); err != nil {
		return a, Fill{}, err
	}
	quantity, err := r.Quantity(a.Wallet, price)
	if err != nil {
		return a, Fill{}, err
	}
	fee := r.FeeRate * quantity * price
	a.Wallet = settle(a.Wallet, 0, fee)
	a.Position = Position{Direction: direction, Quantity: quantity, Entry: price, OpenedAt: at}
	return a, a.fill(Opened, a.Position, price, 0, fee, at), nil
}

// Close closes the position at price.
func (a Account) Close(r Rules, price float64, at time.Time) (Account, Fill, error) {
	p := a.Position
	if p.Direction == 0 {
		return a, Fill{}, errors.New("paper: no position to close")
	}
	if err := checkPrice(price); err != nil {
		return a, Fill{}, err
	}
	pnl, fee := p.PnL(price), r.FeeRate*p.Quantity*price
	a.Wallet = settle(a.Wallet, pnl, fee)
	a.Position = Position{}
	return a, a.fill(Closed, p, price, pnl, fee, at), nil
}

func (a Account) fill(action Action, p Position, price, pnl, fee float64, at time.Time) Fill {
	return Fill{Action: action, At: at, OpenedAt: p.OpenedAt, Direction: p.Direction, Quantity: p.Quantity, Price: price, PnL: pnl, Fee: fee, Wallet: a.Wallet}
}

// settle books a gain and a cost. A wallet cannot go below 0: on Lighter the
// insurance fund takes a loss beyond it. The conversions keep the compiler
// from fusing the operations, which would round differently on arm64.
func settle(wallet, gain, cost float64) float64 {
	return math.Max(0, float64(wallet+float64(gain))-float64(cost))
}

func checkPrice(price float64) error {
	if !(price > 0) || math.IsInf(price, 0) {
		return fmt.Errorf("paper: price %v is not a positive number", price)
	}
	return nil
}
