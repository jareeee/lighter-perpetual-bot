// Package model turns features into a prediction and a direction
// (CONTRACT.md, "Evaluating a boundary", steps 3 and 5). Step 4, rejecting
// a non-finite prediction, is the evaluator's job: Predict returns Inf and
// NaN as they are.
package model

import "errors"

// ErrLengthMismatch means there is not exactly one weight per feature. A
// validated strategy never hits it.
var ErrLengthMismatch = errors.New("weights and features differ in length")

// Predict returns (w[0]*x[0] + ... + w[m-1]*x[m-1]) + bias, summed left to
// right from 0.0. The explicit float64 conversion rounds each product
// before the add, so the compiler cannot fuse them into one FMA
// instruction (it may on arm64), and every platform gives the same bits.
func Predict(weights, x []float64, bias float64) (float64, error) {
	if len(weights) != len(x) {
		return 0, ErrLengthMismatch
	}
	acc := 0.0
	for j := range weights {
		acc += float64(weights[j] * x[j])
	}
	return acc + bias, nil
}
