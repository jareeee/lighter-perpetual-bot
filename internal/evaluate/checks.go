// Package evaluate evaluates a strategy at a decision boundary
// (CONTRACT.md, "Evaluating a boundary").
package evaluate

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// Interval is the candle interval of strategy contract v1.
const Interval = 12 * time.Hour

// Candle is one 12H candle: its open time and close price.
type Candle struct {
	OpenTime time.Time
	Close    float64
}

func fail(code, format string, args ...any) *InputError {
	return &InputError{Code: code, Reason: fmt.Sprintf(format, args...)}
}

// checkInputs runs input checks 1 to 6 in contract order and returns the
// first violation. Check 7 needs the prediction, so Evaluate runs it.
// Every candle is checked; candles are never re-sorted or de-duplicated.
// Times are compared as wall-clock instants, so any time zone works; a
// monotonic clock reading (from time.Now) is stripped so it cannot change
// a comparison.
func checkInputs(s strategy.Strategy, boundary time.Time, candles []Candle) error {
	b := boundary.Round(0).UTC()
	if !slices.Contains(s.DecisionHoursUTC, b.Hour()) || b.Minute() != 0 || b.Second() != 0 || b.Nanosecond() != 0 {
		return fail(CodeMisalignedBoundary, "boundary is not HH:00:00Z on a decision hour")
	}
	// len(candles) == 0 cannot pass a validated strategy's minimum (>= 2),
	// but is guarded so the checks below can index the last candle.
	if len(candles) < s.MinHistoryCandles || len(candles) == 0 {
		return fail(CodeInsufficientHistory, "need min_history_candles candles")
	}
	times := make([]time.Time, len(candles))
	for i, c := range candles {
		times[i] = c.OpenTime.Round(0)
	}
	for i := 1; i < len(times); i++ {
		if times[i].Before(times[i-1]) {
			return fail(CodeUnsorted, "candle %d opens before candle %d", i, i-1)
		}
	}
	for i := 1; i < len(times); i++ {
		if times[i].Sub(times[i-1]) != Interval {
			return fail(CodeGap, "candle %d does not open 12h after candle %d", i, i-1)
		}
	}
	if !times[len(times)-1].Equal(b.Add(-Interval)) {
		return fail(CodeMisalignedEnd, "newest candle does not open 12h before the boundary")
	}
	for i, c := range candles {
		if math.IsNaN(c.Close) || math.IsInf(c.Close, 0) || c.Close <= 0 {
			return fail(CodeInvalidClose, "candle %d close is not finite and > 0", i)
		}
	}
	return nil
}
