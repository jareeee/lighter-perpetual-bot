package lighter

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"time"
)

// fundingInterval is how often Lighter settles funding.
const fundingInterval = time.Hour

// Funding is one hourly funding payment.
type Funding struct {
	Time time.Time
	// LongPays is how much a long position pays per unit of the base asset,
	// in the quote asset (USD per ETH). Shorts receive it. It is negative
	// when shorts pay longs.
	LongPays float64
}

// Fundings returns the funding payments in (start, end], oldest first: what
// a position opened at start and held through end pays or receives. Missing
// hours are not filled in.
func (c *Client) Fundings(ctx context.Context, marketID int, start, end time.Time) ([]Funding, error) {
	if !start.Before(end) {
		return nil, errors.New("lighter: fundings: start must be before end")
	}
	// Payments are on the hour, so these are the same payments as [first,
	// last+1h).
	first := start.Truncate(fundingInterval).Add(fundingInterval)
	past := end.Truncate(fundingInterval).Add(fundingInterval)
	return pageBack(first, past, fundingInterval, func(pageEnd time.Time) ([]Funding, time.Time, error) {
		return c.fundingPage(ctx, marketID, first, pageEnd)
	})
}

// wireFunding is a payment as the API sends it. Unlike a candle, its time
// is in seconds. Its rate is not used: it is value as a percentage of the
// price, rounded to 4 decimals.
type wireFunding struct {
	Timestamp *int64 `json:"timestamp"`
	Value     string `json:"value"`
	Direction string `json:"direction"` // the side that pays
}

// fundingPage makes one request for the payments in [first, pageEnd).
func (c *Client) fundingPage(ctx context.Context, marketID int, first, pageEnd time.Time) (kept []Funding, oldest time.Time, err error) {
	query := url.Values{
		"market_id":  {strconv.Itoa(marketID)},
		"resolution": {"1h"},
		// Both ends are exclusive here, unlike for candles.
		"start_timestamp": {strconv.FormatInt(first.Add(-fundingInterval).UnixMilli(), 10)},
		"end_timestamp":   {strconv.FormatInt(pageEnd.UnixMilli(), 10)},
		"count_back":      {"0"},
	}
	var resp struct {
		Resolution string        `json:"resolution"`
		Fundings   []wireFunding `json:"fundings"`
	}
	if _, err := c.get(ctx, "/fundings", query, &resp); err != nil {
		return nil, time.Time{}, err
	}
	if resp.Resolution != "1h" {
		return nil, time.Time{}, fmt.Errorf("lighter: asked for 1h fundings, got %q", resp.Resolution)
	}
	if resp.Fundings == nil {
		return nil, time.Time{}, errors.New("lighter: fundings: the response has no funding list")
	}
	var previous time.Time
	for i, w := range resp.Fundings {
		f, err := w.funding()
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("lighter: funding %d: %w", i, err)
		}
		if !f.Time.Before(pageEnd) {
			return nil, time.Time{}, fmt.Errorf("lighter: funding %d is at or after the requested end", i)
		}
		if i == 0 {
			oldest = f.Time
		} else if !previous.Before(f.Time) {
			return nil, time.Time{}, fmt.Errorf("lighter: funding %d is not after funding %d", i, i-1)
		}
		previous = f.Time
		if !f.Time.Before(first) {
			kept = append(kept, f)
		}
	}
	return kept, oldest, nil
}

// funding checks one payment and converts it.
func (w wireFunding) funding() (Funding, error) {
	if w.Timestamp == nil {
		return Funding{}, errors.New("timestamp is missing")
	}
	// 1e9 to 1e12 is 2001 to far in the future in seconds, and catches a
	// timestamp in milliseconds.
	if s := *w.Timestamp; s < minMillis/1000 || s >= minMillis || s%3600 != 0 {
		return Funding{}, fmt.Errorf("time %d is not on the hour in seconds", s)
	}
	value, err := parseFinite(w.Value)
	if err != nil {
		return Funding{}, fmt.Errorf("value: %w", err)
	}
	if value < 0 {
		return Funding{}, fmt.Errorf("value %v is negative; the direction gives the sign", value)
	}
	switch w.Direction {
	case "long":
	case "short":
		value = -value
	default:
		return Funding{}, fmt.Errorf("unknown direction %q", w.Direction)
	}
	return Funding{Time: time.Unix(*w.Timestamp, 0).UTC(), LongPays: value}, nil
}

// parseFinite parses a decimal number the API sends as a string.
func parseFinite(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%q is not a finite number", s)
	}
	return v, nil
}
