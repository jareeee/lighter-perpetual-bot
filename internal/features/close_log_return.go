// Package features computes strategy features from candle closes
// (CONTRACT.md, "Evaluating a boundary", steps 1 and 2).
package features

import "math"

// Returns gives returns[i] = ln(closes[i+1] / closes[i]) for i in 0..n-2.
// The division comes first, then the log, as the contract says. math.Log
// follows IEEE 754: ln(+Inf) = +Inf and ln(0) = -Inf.
func Returns(closes []float64) []float64 {
	if len(closes) < 2 {
		return nil
	}
	out := make([]float64, len(closes)-1)
	for i := range out {
		out[i] = math.Log(closes[i+1] / closes[i])
	}
	return out
}

// closeLogReturn is the close_log_return feature: returns[len(returns)-lag],
// so lag 1 is the newest return. The caller guarantees
// 1 <= lag <= len(closes)-1 (min_history_candles covers it).
func closeLogReturn(closes []float64, lag int) float64 {
	r := Returns(closes)
	return r[len(r)-lag]
}
