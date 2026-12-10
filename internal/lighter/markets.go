package lighter

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// Market is one perpetual market from orderBookDetails.
type Market struct {
	Symbol   string `json:"symbol"`
	MarketID *int   `json:"market_id"` // nil if the API left it out
	Type     string `json:"market_type"`
	Status   string `json:"status"`
}

// Markets lists the perpetual markets.
func (c *Client) Markets(ctx context.Context) ([]Market, error) {
	var resp struct {
		Markets []Market `json:"order_book_details"`
	}
	if _, err := c.get(ctx, "/orderBookDetails", url.Values{"filter": {"perp"}}, &resp); err != nil {
		return nil, err
	}
	return resp.Markets, nil
}

// PerpMarketID returns the market id of the active perpetual for symbol.
// The id is looked up, never hardcoded, so a relisting cannot point the bot
// at the wrong market.
func (c *Client) PerpMarketID(ctx context.Context, symbol string) (int, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	markets, err := c.Markets(ctx)
	if err != nil {
		return 0, err
	}
	var found []Market
	for _, m := range markets {
		if m.Symbol == symbol && m.Type == "perp" {
			found = append(found, m)
		}
	}
	switch {
	case len(found) == 0:
		return 0, fmt.Errorf("lighter: no perp market for %q", symbol)
	case len(found) > 1:
		return 0, fmt.Errorf("lighter: %d perp markets for %q", len(found), symbol)
	case found[0].Status != "active":
		return 0, fmt.Errorf("lighter: perp market %q is %s, not active", symbol, found[0].Status)
	case found[0].MarketID == nil:
		// A missing id would decode as 0, which is a real market.
		return 0, fmt.Errorf("lighter: perp market %q has no market_id", symbol)
	}
	return *found[0].MarketID, nil
}
