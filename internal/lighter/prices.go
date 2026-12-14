package lighter

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// Prices is a market's current prices.
type Prices struct {
	Mark  float64 // values positions and decides liquidations
	Index float64 // the spot reference the mark price follows
	Last  float64 // the last trade
	// At is when Lighter produced the response. Responses are cached for
	// some seconds, so it can be older than the request.
	At time.Time
}

// Prices returns the current prices of an active perpetual market. A halted
// market is an error: it stays listed with its last prices.
func (c *Client) Prices(ctx context.Context, marketID int) (Prices, error) {
	var resp struct {
		Markets []struct {
			MarketID *int     `json:"market_id"`
			Status   string   `json:"status"`
			Mark     string   `json:"mark_price"`
			Index    string   `json:"index_price"`
			Last     *float64 `json:"last_trade_price"` // a number, unlike the others
		} `json:"order_book_details"`
	}
	raw, err := c.get(ctx, "/orderBookDetails", url.Values{"market_id": {strconv.Itoa(marketID)}}, &resp)
	if err != nil {
		return Prices{}, err
	}
	if raw.generatedAt.IsZero() {
		return Prices{}, errors.New("lighter: prices: the response has no valid Date header")
	}
	if len(resp.Markets) != 1 || resp.Markets[0].MarketID == nil || *resp.Markets[0].MarketID != marketID {
		return Prices{}, fmt.Errorf("lighter: prices: the response is not for perp market %d alone", marketID)
	}
	m := resp.Markets[0]
	if m.Status != "active" {
		return Prices{}, fmt.Errorf("lighter: prices: perp market %d is %q, not active", marketID, m.Status)
	}
	out := Prices{At: raw.generatedAt}
	if out.Mark, err = parseFinite(m.Mark); err != nil {
		return Prices{}, fmt.Errorf("lighter: mark price: %w", err)
	}
	if out.Index, err = parseFinite(m.Index); err != nil {
		return Prices{}, fmt.Errorf("lighter: index price: %w", err)
	}
	if m.Last == nil {
		return Prices{}, errors.New("lighter: last trade price is missing")
	}
	out.Last = *m.Last
	if out.Mark <= 0 || out.Index <= 0 || out.Last <= 0 {
		return Prices{}, fmt.Errorf("lighter: prices must be positive: mark %v, index %v, last %v", out.Mark, out.Index, out.Last)
	}
	return out, nil
}
