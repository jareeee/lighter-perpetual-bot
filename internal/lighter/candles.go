package lighter

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// Resolution is a candle length the API offers.
type Resolution struct {
	name string
	dur  time.Duration
}

// Resolution4h is the source of the strategy's 12H candles: Lighter's own
// 12h candles open at 00:00 and 12:00 UTC, which the contract rejects.
var Resolution4h = Resolution{"4h", 4 * time.Hour}

// Duration is the length of one candle.
func (r Resolution) Duration() time.Duration { return r.dur }

// Candle is one closed candle. Prices are trade prices.
type Candle struct {
	OpenTime    time.Time
	Open        float64
	High        float64
	Low         float64
	Close       float64
	BaseVolume  float64
	QuoteVolume float64
	LastTradeID int64
}

// Candles returns the closed candles that lie entirely in [start, end),
// oldest first. A candle still in progress is left out, judged by the local
// clock. Missing candles are not filled in: the caller checks for gaps.
func (c *Client) Candles(ctx context.Context, marketID int, res Resolution, start, end time.Time) ([]Candle, error) {
	if res.dur <= 0 {
		return nil, errors.New("lighter: candles: no resolution given")
	}
	if !start.Before(end) {
		return nil, errors.New("lighter: candles: start must be before end")
	}
	closedBy := end
	if now := c.now(); now.Before(end) {
		closedBy = now
	}

	// A call returns at most 500 candles, the newest in the range, so page
	// backwards from end.
	var out []Candle
	for pageEnd := end; start.Before(pageEnd); {
		page, err := c.candlePage(ctx, marketID, res, start, pageEnd)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		for _, k := range slices.Backward(page) {
			// The API rounds start down to the candle grid.
			if !k.OpenTime.Before(start) && !k.OpenTime.Add(res.dur).After(closedBy) {
				out = append(out, k)
			}
		}
		pageEnd = page[0].OpenTime
	}
	slices.Reverse(out)
	return out, nil
}

// wireCandle is a candle as the API sends it. Pointers tell a missing field
// from a zero.
type wireCandle struct {
	T      *int64   `json:"t"` // open time, milliseconds
	Open   *float64 `json:"o"`
	High   *float64 `json:"h"`
	Low    *float64 `json:"l"`
	Close  *float64 `json:"c"`
	Base   *float64 `json:"v"`
	Quote  *float64 `json:"V"`
	LastID *int64   `json:"i"`
}

// candlePage makes one request. The result is strictly ascending and every
// candle opens before end, so paging always moves back.
func (c *Client) candlePage(ctx context.Context, marketID int, res Resolution, start, end time.Time) ([]Candle, error) {
	query := url.Values{
		"market_id":       {strconv.Itoa(marketID)},
		"resolution":      {res.name},
		"start_timestamp": {strconv.FormatInt(start.UnixMilli(), 10)},
		"end_timestamp":   {strconv.FormatInt(end.UnixMilli(), 10)},
		// Anything above 0 makes the API reach back before start.
		"count_back": {"0"},
	}
	var resp struct {
		Resolution string       `json:"r"`
		Candles    []wireCandle `json:"c"`
	}
	if _, err := c.get(ctx, "/candles", query, &resp); err != nil {
		return nil, err
	}
	if resp.Resolution != res.name {
		return nil, fmt.Errorf("lighter: asked for %s candles, got %q", res.name, resp.Resolution)
	}
	out := make([]Candle, 0, len(resp.Candles))
	for i, w := range resp.Candles {
		k, err := w.candle(res)
		if err != nil {
			return nil, fmt.Errorf("lighter: candle %d: %w", i, err)
		}
		if !k.OpenTime.Before(end) {
			return nil, fmt.Errorf("lighter: candle %d opens at or after the requested end", i)
		}
		if i > 0 && !out[i-1].OpenTime.Before(k.OpenTime) {
			return nil, fmt.Errorf("lighter: candle %d does not open after candle %d", i, i-1)
		}
		out = append(out, k)
	}
	return out, nil
}

// candle checks one wire candle and converts it.
func (w wireCandle) candle(res Resolution) (Candle, error) {
	if w.T == nil || w.Open == nil || w.High == nil || w.Low == nil || w.Close == nil ||
		w.Base == nil || w.Quote == nil || w.LastID == nil {
		return Candle{}, errors.New("a field is missing")
	}
	// Unix time 0 is a 00:00 UTC, so the candle grid is the multiples of
	// the resolution. minMillis catches a timestamp in seconds.
	if *w.T < minMillis || *w.T%res.dur.Milliseconds() != 0 {
		return Candle{}, fmt.Errorf("open time %d is not on the %s grid in milliseconds", *w.T, res.name)
	}
	o, h, l, cl := *w.Open, *w.High, *w.Low, *w.Close
	if l <= 0 || l > min(o, cl) || h < max(o, cl) {
		return Candle{}, fmt.Errorf("prices are inconsistent: open %v, high %v, low %v, close %v", o, h, l, cl)
	}
	if *w.Base < 0 || *w.Quote < 0 {
		return Candle{}, fmt.Errorf("negative volume: %v, %v", *w.Base, *w.Quote)
	}
	return Candle{
		OpenTime: time.UnixMilli(*w.T).UTC(),
		Open:     o, High: h, Low: l, Close: cl,
		BaseVolume: *w.Base, QuoteVolume: *w.Quote,
		LastTradeID: *w.LastID,
	}, nil
}

// minMillis is 2001-09-09 in milliseconds. A present-day time in seconds is
// far below it.
const minMillis = 1_000_000_000_000
