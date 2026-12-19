package paper

import (
	"math"
	"time"
)

// Liquidated is the action of a fill that Lighter, not the bot, would make.
const Liquidated Action = "liquidation"

// LiquidationPrice is the price at which the account's value falls to the
// maintenance margin. The position is liquidated at or beyond it: below for
// a long, above for a short. It is 0 if there is no position, or if no price
// above 0 would do it.
//
// It solves wallet + d*q*(P-entry) = q*P*m for P. Funding and fees change
// the wallet, so the price moves over the position's life.
func (a Account) LiquidationPrice(r Rules) float64 {
	p := a.Position
	if p.Direction == 0 {
		return 0
	}
	d, m := float64(p.Direction), r.Market.MaintenanceMargin
	return math.Max(0, (p.Entry+float64(-d*(a.Wallet/p.Quantity)))/(1-float64(d*m)))
}

// Liquidate closes the position if the market traded between low and high
// and that range reaches the liquidation price. For a single price, pass it
// twice. It reports whether it did.
//
// The fill is at the liquidation price, or at the nearest price of the range
// if all of it is beyond that. Funding can move the liquidation price past
// the market, and a fill there would invent a gain. The market's liquidation
// fee replaces the trading fee.
func (a Account) Liquidate(r Rules, low, high float64, at time.Time) (Account, Fill, bool) {
	p := a.Position
	price := a.LiquidationPrice(r)
	if price == 0 || p.Direction > 0 && low > price || p.Direction < 0 && high < price {
		return a, Fill{}, false
	}
	if p.Direction > 0 {
		price = math.Min(price, high)
	} else {
		price = math.Max(price, low)
	}
	pnl, fee := p.PnL(price), r.Market.LiquidationFee*p.Quantity*price
	a.Wallet = settle(a.Wallet, pnl, fee)
	a.Position = Position{}
	return a, a.fill(Liquidated, p, price, pnl, fee, at), true
}
