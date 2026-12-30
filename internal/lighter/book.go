package lighter

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// bookOrders is how many orders of each side are read, the most Lighter
// gives.
const bookOrders = 250

// Book is the best part of a market's order book, the best order first.
type Book struct {
	Asks, Bids []Level
	At         time.Time // when Lighter produced the response
}

// Level is a size on offer at a price. Orders at the same price are not added
// up, so a price can come more than once.
type Level struct {
	Price, Size float64
}

// Book reads the order book of a perpetual market. The response must be from
// after after, a moment on Lighter's clock, or the error is ErrStale. The
// response does not name its market. A side can be empty.
func (c *Client) Book(ctx context.Context, marketID int, after time.Time) (Book, error) {
	var resp struct {
		Asks []wireOrder `json:"asks"`
		Bids []wireOrder `json:"bids"`
	}
	raw, err := c.get(ctx, "/orderBookOrders", url.Values{"market_id": {strconv.Itoa(marketID)}, "limit": {strconv.Itoa(bookOrders)}}, &resp)
	if err != nil {
		return Book{}, err
	}
	if err := checkFresh(raw.generatedAt, after); err != nil {
		return Book{}, fmt.Errorf("lighter: order book: %w", err)
	}
	b := Book{At: raw.generatedAt}
	if b.Asks, err = side(resp.Asks, 1); err != nil {
		return Book{}, fmt.Errorf("lighter: order book: asks: %w", err)
	}
	if b.Bids, err = side(resp.Bids, -1); err != nil {
		return Book{}, fmt.Errorf("lighter: order book: bids: %w", err)
	}
	if len(b.Asks) > 0 && len(b.Bids) > 0 && b.Bids[0].Price >= b.Asks[0].Price {
		return Book{}, fmt.Errorf("lighter: order book: the best bid %v is not below the best ask %v", b.Bids[0].Price, b.Asks[0].Price)
	}
	return b, nil
}

type wireOrder struct {
	Price string `json:"price"`
	Size  string `json:"remaining_base_amount"`
}

// side converts one side of the book. Its prices must not get better along
// the way: away is 1 if they should rise and -1 if they should fall.
func side(orders []wireOrder, away float64) ([]Level, error) {
	if orders == nil {
		return nil, errors.New("missing")
	}
	out := make([]Level, len(orders))
	for i, o := range orders {
		price, err := parseFinite(o.Price)
		if err != nil {
			return nil, fmt.Errorf("price: %w", err)
		}
		size, err := parseFinite(o.Size)
		if err != nil {
			return nil, fmt.Errorf("size: %w", err)
		}
		if price <= 0 || size <= 0 {
			return nil, fmt.Errorf("an order of %v at %v", size, price)
		}
		if i > 0 && (price-out[i-1].Price)*away < 0 {
			return nil, fmt.Errorf("not sorted: %v comes after %v", price, out[i-1].Price)
		}
		out[i] = Level{Price: price, Size: size}
	}
	return out, nil
}
