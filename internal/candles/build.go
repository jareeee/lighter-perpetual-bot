// Package candles builds the strategy's 12H candles from Lighter's 4h
// source candles.
package candles

import (
	"fmt"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/evaluate"
	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// sourceInterval is the length of a source candle.
const sourceInterval = 4 * time.Hour

// perWindow is how many source candles make one 12H candle.
const perWindow = int(evaluate.Interval / sourceInterval)

// Build12H builds 12H candles that open at startHour UTC and 12 hours
// later, oldest first. source is closed 4h candles, oldest first. Only
// start hours that are multiples of 4 can be built, though the contract
// allows any hour.
//
// Only complete windows produce a candle. A window with a source candle
// missing is left out, never filled in, and so are the partial windows at
// either end of source. The evaluator then reports a gap, or
// misaligned_end if the newest window is missing, or insufficient_history
// if too few are left.
func Build12H(source []lighter.Candle, startHour int) ([]lighter.Candle, error) {
	if startHour < 0 || startHour > 23 {
		return nil, fmt.Errorf("candles: start hour %d is not in 0..23", startHour)
	}
	if startHour%4 != 0 {
		return nil, fmt.Errorf("candles: 12H candles that open at hour %d cannot be built from 4h candles", startHour)
	}
	for i, c := range source {
		if !c.OpenTime.Equal(c.OpenTime.Truncate(sourceInterval)) {
			return nil, fmt.Errorf("candles: source candle %d opens off the 4h grid", i)
		}
		if i > 0 && !source[i-1].OpenTime.Before(c.OpenTime) {
			return nil, fmt.Errorf("candles: source candle %d does not open after candle %d", i, i-1)
		}
	}

	var out []lighter.Candle
	for len(source) > 0 {
		open := WindowOpen(source[0].OpenTime, startHour)
		n := 1
		for n < len(source) && source[n].OpenTime.Before(open.Add(evaluate.Interval)) {
			n++
		}
		// The candles are on the grid and distinct, so a full count means
		// that none is missing.
		if n == perWindow {
			out = append(out, merge(source[:n]))
		}
		source = source[n:]
	}
	return out, nil
}

// WindowOpen is the open time of the 12H window that contains t, for
// windows that open at startHour UTC and 12 hours later. It is also the
// strategy's newest boundary at t.
func WindowOpen(t time.Time, startHour int) time.Time {
	shift := time.Duration(startHour) * time.Hour
	return t.UTC().Add(-shift).Truncate(evaluate.Interval).Add(shift)
}

// merge makes one candle of a complete window.
func merge(window []lighter.Candle) lighter.Candle {
	out := window[0]
	for _, c := range window[1:] {
		out.High = max(out.High, c.High)
		out.Low = min(out.Low, c.Low)
		out.Close = c.Close
		out.BaseVolume += c.BaseVolume
		out.QuoteVolume += c.QuoteVolume
		out.LastTradeID = c.LastTradeID
	}
	return out
}
