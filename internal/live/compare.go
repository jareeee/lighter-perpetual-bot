package live

import (
	"math"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Pair is what a paper account and a shadow or live account did at one
// boundary. A decision is nil if the account has none stored.
type Pair struct {
	Boundary      time.Time
	Paper, Live   *paper.Decision
	OtherStrategy bool    // the two used different strategy files
	Trades        []Trade // of the shadow or live account, oldest first
}

// Verdict is how the two decisions of a Pair compare.
type Verdict string

const (
	Same     Verdict = "same"
	Neither  Verdict = "neither" // no direction on both sides, such as after a gap
	Differs  Verdict = "DIFFERS"
	Unpaired Verdict = "missing" // one side has nothing stored
)

// Verdict compares the decisions. The settled close must be the same too:
// with another one, the same direction is luck.
func (p Pair) Verdict() Verdict {
	switch {
	case p.Paper == nil || p.Live == nil:
		return Unpaired
	case p.OtherStrategy:
		return Differs
	case p.Paper.Reason != "" && p.Live.Reason != "":
		return Neither
	case p.Paper.Reason != p.Live.Reason || p.Paper.Direction != p.Live.Direction || p.Paper.Close != p.Live.Close:
		return Differs
	}
	return Same
}

// Cost is what the fills of a Pair, or of several, cost against the price of
// the account's own decision. Paper reads its price by the same rule, but at
// a moment of its own, so the two can differ.
type Cost struct {
	Fills int
	Paid  float64 // USD, above 0 if the fills were worse
	Value float64 // USD, traded at the price of the decision
}

// Cost adds up the trades. A size step is 10^-sizeDecimals and a price tick
// 10^-priceDecimals.
func (p Pair) Cost(sizeDecimals, priceDecimals int) Cost {
	var c Cost
	if p.Live == nil || p.Live.Reason != "" {
		return c
	}
	for _, t := range p.Trades {
		size := float64(t.Size) / math.Pow10(sizeDecimals)
		worse := float64(t.Price)/math.Pow10(priceDecimals) - p.Live.Price
		if !t.Buy {
			worse = -worse
		}
		c = c.Add(Cost{Fills: 1, Paid: worse*size + t.Fee, Value: p.Live.Price * size})
	}
	return c
}

// Add is the cost of both.
func (c Cost) Add(d Cost) Cost {
	return Cost{Fills: c.Fills + d.Fills, Paid: c.Paid + d.Paid, Value: c.Value + d.Value}
}

// BasisPoints is the cost of trading one way, 0 without a fill.
func (c Cost) BasisPoints() float64 {
	if c.Value == 0 {
		return 0
	}
	return c.Paid / c.Value * 1e4
}
