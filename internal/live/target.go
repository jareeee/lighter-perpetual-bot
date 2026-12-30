// Package live works out which orders bring a Lighter account to the
// position that the strategy asks for. It does no I/O and reads no clock, so
// the same inputs always give the same orders.
//
// Sizes are whole steps of the market and prices whole ticks, so that a
// difference of two sizes is exact.
package live

import (
	"errors"
	"fmt"
	"math"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Limits is the user's money settings for live trading.
type Limits struct {
	Leverage       float64
	MarginFraction float64 // the share of the equity used as margin
	MaxPosition    float64 // the largest position, in USD at the decision's price
	MinEquity      float64 // at or under it, the account must be flat
}

// Reason says why the target is flat although the strategy asks for a
// position, or why there is no order.
type Reason string

// The reasons.
const (
	ReasonLowEquity Reason = "low_equity" // at or under Limits.MinEquity
	ReasonTooSmall  Reason = "too_small"  // under the market's minimum order
	ReasonOnTarget  Reason = "on_target"
	ReasonNoQuote   Reason = "no_quote" // that side of the order book is empty
)

// hair makes up for a product that falls just short of a whole number.
const hair = 1e-12

// Target returns the position to hold in steps, negative for a short. If it
// is flat although direction is not 0, the reason says why.
//
// The size is the one the paper engine opens with, up to MaxPosition. An
// error means that no target can be worked out. A direction of 0 needs no
// numbers, so it never fails.
func Target(l Limits, m lighter.Specs, direction int, equity, price float64) (int64, Reason, error) {
	switch {
	case direction < -1 || direction > 1:
		return 0, "", fmt.Errorf("live: direction %d", direction)
	case direction == 0:
		return 0, "", nil
	case !(l.Leverage > 0 && l.MarginFraction > 0 && l.MarginFraction <= 1 && l.MaxPosition > 0 && l.MinEquity >= 0):
		return 0, "", errors.New("live: a limit is missing or out of its range")
	case math.IsNaN(equity) || math.IsInf(equity, 0):
		return 0, "", errors.New("live: the equity is not a finite number")
	case equity <= l.MinEquity:
		return 0, ReasonLowEquity, nil
	case !(price > 0) || math.IsInf(price, 0):
		return 0, "", fmt.Errorf("live: price %v is not a positive number", price)
	case !(l.Leverage*m.MinInitialMargin <= 1+hair):
		// Paper would quietly use the market's maximum instead.
		return 0, "", errors.New("live: the leverage is above the market's maximum")
	}
	rules := paper.Rules{Leverage: l.Leverage, MarginFraction: l.MarginFraction, Market: m}
	quantity, err := rules.Quantity(equity, price)
	if errors.Is(err, paper.ErrTooSmall) {
		return 0, ReasonTooSmall, nil
	} else if err != nil {
		return 0, "", err
	}
	size, err := Steps(quantity, m)
	if err != nil {
		return 0, "", err
	}
	most := math.Floor(l.MaxPosition / price * math.Pow10(m.SizeDecimals) * (1 + hair))
	if most < float64(size) {
		size = int64(most)
		if tooSmall(size, price, m) {
			return 0, ReasonTooSmall, nil
		}
	}
	return size * int64(direction), "", nil
}

// Steps converts a size, such as an account's position, to whole steps.
func Steps(size float64, m lighter.Specs) (int64, error) {
	steps, err := units(size, m.SizeDecimals)
	if err != nil {
		return 0, fmt.Errorf("live: size: %w", err)
	}
	return steps, nil
}

// Ticks converts a price to whole ticks.
func Ticks(price float64, m lighter.Specs) (int64, error) {
	ticks, err := units(price, m.PriceDecimals)
	if err != nil {
		return 0, fmt.Errorf("live: price: %w", err)
	}
	return ticks, nil
}

// units converts v to whole multiples of 10^-decimals.
func units(v float64, decimals int) (int64, error) {
	exact := v * math.Pow10(decimals)
	whole := math.Round(exact)
	if !(math.Abs(exact-whole) < 1e-3) || math.Abs(whole) > 1<<48 {
		return 0, fmt.Errorf("%v is not a whole number of units with %d decimals", v, decimals)
	}
	return int64(whole), nil
}

// tooSmall reports whether an order is under the market's minimum.
func tooSmall(steps int64, price float64, m lighter.Specs) bool {
	size := float64(steps) / math.Pow10(m.SizeDecimals)
	return steps <= 0 || size < m.MinBase || size*price*(1+hair) < m.MinQuote
}
