package lighter

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
)

// marginUnit is what Lighter's margin fractions count: 120 is 1.2%. The API
// docs do not say so; it is the scale the official Python SDK uses.
const marginUnit = 10_000

// Specs is what a perpetual market allows and demands. Fractions are of a
// position's notional at the mark price.
type Specs struct {
	MinInitialMargin  float64 // 1 over this is the highest leverage
	MaintenanceMargin float64 // below this, the position is liquidated
	LiquidationFee    float64 // at most this is charged on a liquidation
	SizeDecimals      int     // a size is a multiple of 10^-SizeDecimals
	PriceDecimals     int     // a price is a multiple of 10^-PriceDecimals
	MinBase           float64 // the smallest order, in the base asset
	MinQuote          float64 // the smallest order, in the quote asset
}

// Specs returns the margin and size rules of an active perpetual market.
func (c *Client) Specs(ctx context.Context, marketID int) (Specs, error) {
	var resp struct {
		Markets []wireSpecs `json:"order_book_details"`
	}
	if _, err := c.get(ctx, "/orderBookDetails", url.Values{"market_id": {strconv.Itoa(marketID)}}, &resp); err != nil {
		return Specs{}, err
	}
	if len(resp.Markets) != 1 || resp.Markets[0].MarketID == nil || *resp.Markets[0].MarketID != marketID {
		return Specs{}, fmt.Errorf("lighter: specs: the response is not for perp market %d alone", marketID)
	}
	m := resp.Markets[0]
	if m.Status != "active" {
		return Specs{}, fmt.Errorf("lighter: specs: perp market %d is %q, not active", marketID, m.Status)
	}
	s, err := m.specs()
	if err != nil {
		return Specs{}, fmt.Errorf("lighter: specs: %w", err)
	}
	return s, nil
}

// wireSpecs holds the rules as the API sends them. A missing number is nil
// or "", never 0, which would mean a market without margin.
type wireSpecs struct {
	MarketID          *int   `json:"market_id"`
	Status            string `json:"status"`
	MinInitialMargin  *int   `json:"min_initial_margin_fraction"`
	MaintenanceMargin *int   `json:"maintenance_margin_fraction"`
	LiquidationFee    string `json:"liquidation_fee"` // in percent
	SizeDecimals      *int   `json:"supported_size_decimals"`
	PriceDecimals     *int   `json:"supported_price_decimals"`
	MinBase           string `json:"min_base_amount"`
	MinQuote          string `json:"min_quote_amount"`
}

// specs checks and converts the rules.
func (w wireSpecs) specs() (Specs, error) {
	if w.MinInitialMargin == nil || w.MaintenanceMargin == nil || w.SizeDecimals == nil || w.PriceDecimals == nil {
		return Specs{}, errors.New("a margin fraction or the size or price decimals are missing")
	}
	initial, maintenance := *w.MinInitialMargin, *w.MaintenanceMargin
	// A position opened at the highest leverage must not be liquidated at
	// once, so the order of the two also catches a change of meaning.
	if maintenance <= 0 || maintenance >= initial || initial > marginUnit {
		return Specs{}, fmt.Errorf("want 0 < maintenance margin < initial margin <= %d, got %d and %d", marginUnit, maintenance, initial)
	}
	if *w.SizeDecimals < 0 || *w.SizeDecimals > 18 {
		return Specs{}, fmt.Errorf("size decimals %d are not in 0 to 18", *w.SizeDecimals)
	}
	if *w.PriceDecimals < 0 || *w.PriceDecimals > 18 {
		return Specs{}, fmt.Errorf("price decimals %d are not in 0 to 18", *w.PriceDecimals)
	}
	s := Specs{
		MinInitialMargin:  float64(initial) / marginUnit,
		MaintenanceMargin: float64(maintenance) / marginUnit,
		SizeDecimals:      *w.SizeDecimals,
		PriceDecimals:     *w.PriceDecimals,
	}
	percent, err := parseFinite(w.LiquidationFee)
	if err != nil {
		return Specs{}, fmt.Errorf("liquidation fee: %w", err)
	}
	if percent < 0 || percent > 100 {
		return Specs{}, fmt.Errorf("liquidation fee %v is not a percentage", percent)
	}
	s.LiquidationFee = percent / 100
	if s.MinBase, err = parseFinite(w.MinBase); err != nil {
		return Specs{}, fmt.Errorf("minimum base amount: %w", err)
	}
	if s.MinQuote, err = parseFinite(w.MinQuote); err != nil {
		return Specs{}, fmt.Errorf("minimum quote amount: %w", err)
	}
	if math.Min(s.MinBase, s.MinQuote) < 0 {
		return Specs{}, fmt.Errorf("minimum amounts must not be negative: %v and %v", s.MinBase, s.MinQuote)
	}
	return s, nil
}
