package evaluate

import (
	"errors"
	"math"
	"testing"
)

func TestEvaluateByHand(t *testing.T) {
	// Main example: lags 1, 2, 5; weights [0.8, -0.35, 0.15]; bias 0.0005.
	s := example(t)
	c := window(boundary, 6)
	closes := []float64{1000, 1100, 1000, 1250, 1000, 1500}
	for i := range c {
		c[i].Close = closes[i]
	}
	got, err := Evaluate(s, boundary, c)
	if err != nil {
		t.Fatal(err)
	}
	x := []float64{math.Log(1500.0 / 1000.0), math.Log(1000.0 / 1250.0), math.Log(1100.0 / 1000.0)}
	want := (0.0 + float64(0.8*x[0]) + float64(-0.35*x[1]) + float64(0.15*x[2])) + 0.0005
	if len(got.Features) != 3 || got.Features[0] != x[0] || got.Features[1] != x[1] || got.Features[2] != x[2] {
		t.Errorf("Features = %v, want %v", got.Features, x)
	}
	if got.Prediction != want || got.Direction != 1 {
		t.Errorf("Prediction = %v, direction %d; want %v, 1", got.Prediction, got.Direction, want)
	}
}

func TestEvaluateNonFinitePrediction(t *testing.T) {
	c := window(boundary, 6)
	c[4].Close, c[5].Close = 1e-300, 1e300 // the newest return overflows to +Inf
	_, err := Evaluate(example(t), boundary, c)
	var ie *InputError
	if !errors.As(err, &ie) || ie.Code != CodeNonFinitePrediction {
		t.Errorf("Evaluate = %v, want %s", err, CodeNonFinitePrediction)
	}
}

func TestEvaluateReportsInputErrors(t *testing.T) {
	_, err := Evaluate(example(t), boundary, window(boundary, 5))
	var ie *InputError
	if !errors.As(err, &ie) || ie.Code != CodeInsufficientHistory {
		t.Errorf("Evaluate = %v, want %s", err, CodeInsufficientHistory)
	}
}

func TestEvaluateUnvalidatedLagIsNotAnInputError(t *testing.T) {
	s := example(t)
	s.Features[0].Lag = 0 // the validator would reject this
	_, err := Evaluate(s, boundary, window(boundary, 6))
	var ie *InputError
	if err == nil || errors.As(err, &ie) {
		t.Errorf("Evaluate = %v, want a plain error, not an *InputError", err)
	}
}
