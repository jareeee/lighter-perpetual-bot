package live

import (
	"fmt"
	"math"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// Fill is a part of an order that traded.
type Fill struct {
	TradeID int64
	At      time.Time
	Size    int64 // in steps
	Price   int64 // in ticks
	Fee     float64
}

// maxLevels is more than the prices that one response of the order book has.
const maxLevels = 1000

// Match fills an order from the book as Lighter fills a market order: from
// the best price on, up to the order's worst price. What is left over is
// cancelled, so the fills can be for less than the order, or none at all.
//
// There is one fill for each price. Its trade id is made up from the order's
// client order id, so the same order always gives the same ids.
func Match(clientOrderID int64, o Order, b lighter.Book, m lighter.Specs) ([]Fill, error) {
	levels, against := b.Bids, int64(-1)
	if o.Buy {
		levels, against = b.Asks, 1
	}
	left := o.Size
	var fills []Fill
	for _, l := range levels {
		price, err := units(l.Price, m.PriceDecimals)
		if err != nil {
			return nil, fmt.Errorf("live: order book: price: %w", err)
		}
		size, err := Steps(l.Size, m)
		if err != nil {
			return nil, fmt.Errorf("order book: %w", err)
		}
		if left == 0 || (price-o.Price)*against > 0 {
			break
		}
		size = min(size, left)
		left -= size
		if n := len(fills); n > 0 && fills[n-1].Price == price {
			fills[n-1].Size += size
			continue
		}
		fills = append(fills, Fill{TradeID: clientOrderID*maxLevels + int64(len(fills)), At: b.At, Size: size, Price: price})
	}
	return fills, nil
}

// Virtual is the account that stands in for the one on Lighter in shadow. It
// is worked out from its fills alone, so it needs no record of its own.
//
// It is simpler than a real account: it pays no funding, is never liquidated,
// and its orders are not checked for margin. Without funding its equity
// drifts away from paper's, and its sizes with it.
type Virtual struct {
	Initial  float64 // the equity it started with
	Position int64   // in steps, negative for a short
	// cash is what the fills brought in, less what they cost, in steps
	// times ticks. Whole numbers do not collect rounding errors.
	cash int64
}

// Apply books a fill of an order.
func (v *Virtual) Apply(buy bool, f Fill) {
	size := f.Size
	if !buy {
		size = -size
	}
	v.Position += size
	v.cash -= size * f.Price
}

// Equity is what the account is worth at a mark price.
func (v Virtual) Equity(mark float64, m lighter.Specs) float64 {
	cash := float64(v.cash) / math.Pow10(m.SizeDecimals+m.PriceDecimals)
	size := float64(v.Position) / math.Pow10(m.SizeDecimals)
	// The conversion keeps the compiler from fusing the operations, which
	// would round differently on arm64.
	return v.Initial + cash + float64(size*mark)
}
