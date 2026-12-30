package live

import (
	"fmt"
	"math"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// Order is a market order: what cannot fill at Price or better is cancelled.
type Order struct {
	Buy        bool
	Size       int64 // in steps, above 0
	Price      int64 // the worst price, in ticks
	ReduceOnly bool
}

// Quote is the best prices in the order book. A side without orders is 0.
type Quote struct {
	Ask, Bid float64
}

// Next returns the next order on the way from position to target, both in
// steps and negative for a short, or the reason why there is none.
//
// A flip is two orders, and Next returns only the first: a reduce-only close.
// Once that has filled, the caller must read the account again and work out
// the target from its equity then. If the second order fails, the account is
// flat. After a fill in part, the caller keeps the target and calls Next with
// what the position is now.
//
// A difference under the market's minimum order is not traded, unless the
// order closes the position.
func Next(target, position int64, q Quote, slippage float64, m lighter.Specs) (Order, Reason, error) {
	if !(slippage >= 0 && slippage < 1) {
		return Order{}, "", fmt.Errorf("live: slippage %v is not in 0 to 1", slippage)
	}
	if target == position {
		return Order{}, ReasonOnTarget, nil
	}
	closes := position != 0 && (target == 0 || target > 0 != (position > 0))
	if closes {
		target = 0
	}
	change := target - position
	o := Order{Buy: change > 0, Size: max(change, -change), ReduceOnly: closes || position != 0 && change > 0 != (position > 0)}
	best := q.Bid
	if o.Buy {
		best = q.Ask
	}
	if best == 0 {
		return Order{}, ReasonNoQuote, nil
	}
	ticks, err := units(best, m.PriceDecimals)
	if err != nil || ticks <= 0 {
		return Order{}, "", fmt.Errorf("live: the best price %v is not a price of this market", best)
	}
	// Rounded towards the best price, so never beyond the slippage limit.
	if o.Buy {
		o.Price = int64(math.Floor(float64(ticks) * (1 + slippage) * (1 + hair)))
	} else {
		o.Price = int64(math.Ceil(float64(ticks) * (1 - slippage) * (1 - hair)))
	}
	worst := float64(o.Price) / math.Pow10(m.PriceDecimals)
	if !closes && tooSmall(o.Size, min(best, worst), m) {
		return Order{}, ReasonTooSmall, nil
	}
	return o, "", nil
}
