package lighter

import (
	"context"
	"encoding/json"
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
// oldest first. A candle that was still in progress when Lighter produced
// the response is left out, even if it has closed since: its close was not
// final, and a cached response can be several seconds old. Missing candles
// are not filled in: the caller checks for gaps.
func (c *Client) Candles(ctx context.Context, marketID int, res Resolution, start, end time.Time) ([]Candle, error) {
	if res.dur <= 0 {
		return nil, errors.New("lighter: candles: no resolution given")
	}
	if !start.Before(end) {
		return nil, errors.New("lighter: candles: start must be before end")
	}
	// Align the range inwards to the candle grid. The API rounds start up
	// itself, and answers 400 if that leaves an empty range.
	end = end.Truncate(res.dur)
	if aligned := start.Truncate(res.dur); aligned.Before(start) {
		start = aligned.Add(res.dur)
	}

	// A page can stop short of start: a call returns at most 500 candles,
	// the newest in the range, and the CDN ignores start, so it can serve
	// the response to an earlier, shorter request. Page backwards until
	// start is reached or there is nothing older. One empty page is no
	// proof of that, since it can be such a cached response too: step one
	// candle back, which the cache sees as another request, and ask again.
	var out []Candle
	wasEmpty := false
	for pageEnd := end; start.Before(pageEnd); {
		closed, oldest, err := c.candlePage(ctx, marketID, res, start, pageEnd)
		if err != nil {
			return nil, err
		}
		empty := oldest.IsZero()
		if empty && wasEmpty {
			break
		}
		wasEmpty = empty
		if empty {
			pageEnd = pageEnd.Add(-res.dur)
			continue
		}
		slices.Reverse(closed)
		out = append(out, closed...)
		pageEnd = oldest
	}
	slices.Reverse(out)
	return out, nil
}

// wireCandle is a candle as the API sends it. Pointers tell a missing field
// from a zero. The API's spec also lists raw prices O, H, L and C, which it
// does not send today. They are declared because encoding/json would
// otherwise match them to o, h, l and c and overwrite those.
type wireCandle struct {
	T      *int64   `json:"t"` // open time, milliseconds
	Open   *float64 `json:"o"`
	High   *float64 `json:"h"`
	Low    *float64 `json:"l"`
	Close  *float64 `json:"c"`
	Base   *float64 `json:"v"`
	Quote  *float64 `json:"V"`
	LastID *int64   `json:"i"`

	OpenRaw  json.RawMessage `json:"O"`
	HighRaw  json.RawMessage `json:"H"`
	LowRaw   json.RawMessage `json:"L"`
	CloseRaw json.RawMessage `json:"C"`
}

// candlePage makes one request. It returns the candles that open at or
// after start and had closed when Lighter produced the response, and the
// open time of the oldest candle received, kept or not (zero if there was
// none). That time is always before end, so paging always moves back.
func (c *Client) candlePage(ctx context.Context, marketID int, res Resolution, start, end time.Time) (closed []Candle, oldest time.Time, err error) {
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
	raw, err := c.get(ctx, "/candles", query, &resp)
	if err != nil {
		return nil, time.Time{}, err
	}
	if raw.generatedAt.IsZero() {
		return nil, time.Time{}, errors.New("lighter: candles: the response has no valid Date header")
	}
	if resp.Resolution != res.name {
		return nil, time.Time{}, fmt.Errorf("lighter: asked for %s candles, got %q", res.name, resp.Resolution)
	}
	if resp.Candles == nil { // an empty range is [], never null or absent
		return nil, time.Time{}, errors.New("lighter: candles: the response has no candle list")
	}
	var previous time.Time
	for i, w := range resp.Candles {
		open, err := w.openTime(res)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("lighter: candle %d: %w", i, err)
		}
		if !open.Before(end) {
			return nil, time.Time{}, fmt.Errorf("lighter: candle %d opens at or after the requested end", i)
		}
		if i == 0 {
			oldest = open
		} else if !previous.Before(open) {
			return nil, time.Time{}, fmt.Errorf("lighter: candle %d does not open after candle %d", i, i-1)
		}
		previous = open
		// A cached response can reach back before start. Skip unwanted
		// candles before looking at their prices.
		if open.Before(start) || open.Add(res.dur).After(raw.generatedAt) {
			continue
		}
		k, err := w.candle(open)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("lighter: candle %d: %w", i, err)
		}
		closed = append(closed, k)
	}
	return closed, oldest, nil
}

// openTime checks and converts the candle's open time.
func (w wireCandle) openTime(res Resolution) (time.Time, error) {
	if w.T == nil {
		return time.Time{}, errors.New("a field is missing")
	}
	// Unix time 0 is a 00:00 UTC, so the candle grid is the multiples of
	// the resolution. minMillis catches a timestamp in seconds.
	if *w.T < minMillis || *w.T%res.dur.Milliseconds() != 0 {
		return time.Time{}, fmt.Errorf("open time %d is not on the %s grid in milliseconds", *w.T, res.name)
	}
	return time.UnixMilli(*w.T).UTC(), nil
}

// candle checks the other fields and converts the candle.
func (w wireCandle) candle(openTime time.Time) (Candle, error) {
	if w.Open == nil || w.High == nil || w.Low == nil || w.Close == nil ||
		w.Base == nil || w.Quote == nil || w.LastID == nil {
		return Candle{}, errors.New("a field is missing")
	}
	o, h, l, cl := *w.Open, *w.High, *w.Low, *w.Close
	if l <= 0 || l > min(o, cl) || h < max(o, cl) {
		return Candle{}, fmt.Errorf("prices are inconsistent: open %v, high %v, low %v, close %v", o, h, l, cl)
	}
	if *w.Base < 0 || *w.Quote < 0 {
		return Candle{}, fmt.Errorf("negative volume: %v, %v", *w.Base, *w.Quote)
	}
	return Candle{
		OpenTime: openTime,
		Open:     o, High: h, Low: l, Close: cl,
		BaseVolume: *w.Base, QuoteVolume: *w.Quote,
		LastTradeID: *w.LastID,
	}, nil
}

// minMillis is 2001-09-09 in milliseconds. A present-day time in seconds is
// far below it.
const minMillis = 1_000_000_000_000
