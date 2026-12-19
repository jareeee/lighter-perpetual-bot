package paper

import (
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// FundingEvent is one hourly funding payment of a position.
type FundingEvent struct {
	At       time.Time
	OpenedAt time.Time // which position
	LongPays float64   // per unit of the base asset, see lighter.Funding
	Payment  float64   // what the position paid; negative if it received
	Wallet   float64   // after the payment
}

// PayFunding books one payment. It reports false, and changes nothing, if no
// position was open just before the payment: one opened at that very moment
// does not pay it. A position that closes at that moment does, so the caller
// books the payment before the close.
func (a Account) PayFunding(f lighter.Funding) (Account, FundingEvent, bool) {
	p := a.Position
	if p.Direction == 0 || !p.OpenedAt.Before(f.Time) {
		return a, FundingEvent{}, false
	}
	payment := p.Quantity * f.LongPays
	if p.Direction < 0 {
		payment = -payment
	}
	if payment == 0 {
		payment = 0 // not -0
	}
	a.Wallet = settle(a.Wallet, 0, payment)
	return a, FundingEvent{At: f.Time, OpenedAt: p.OpenedAt, LongPays: f.LongPays, Payment: payment, Wallet: a.Wallet}, true
}
