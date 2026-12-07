package model

import (
	"errors"
	"math"
	"testing"
)

func TestPredict(t *testing.T) {
	tests := []struct {
		name          string
		weights, x    []float64
		bias, want    float64
		wantDirection int
	}{
		{"bias pulls below zero", []float64{1, 0}, []float64{0.25, 9}, -0.5, -0.25, -1},
		{"mixed signs", []float64{0.5, -2}, []float64{0.5, 0.125}, 0.125, 0.125, 1},
		{"no features", nil, nil, 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Predict(tt.weights, tt.x, tt.bias)
			if err != nil || got != tt.want || Sign(got) != tt.wantDirection {
				t.Errorf("Predict = %v, %v (direction %d); want %v (direction %d)", got, err, Sign(got), tt.want, tt.wantDirection)
			}
		})
	}
}

func TestPredictDoesNotFuseMultiplyAdd(t *testing.T) {
	// a*b = 1 - 2^-60 exactly, which rounds to 1. Unfused: -1 + 1 = 0.
	// A fused multiply-add would keep the exact product and give -2^-60.
	// Go fuses on arm64 only, so this guard bites in the go-arm64 CI job and
	// on Apple silicon; amd64 runs pass either way.
	a, b := 1+math.Ldexp(1, -30), 1-math.Ldexp(1, -30)
	got, err := Predict([]float64{-1, a}, []float64{1, b}, 0)
	if err != nil || got != 0 || math.Signbit(got) {
		t.Errorf("Predict = %v (%x), want +0: the multiply-add was fused", got, math.Float64bits(got))
	}
}

func TestPredictLengthMismatch(t *testing.T) {
	if _, err := Predict([]float64{1, 2}, []float64{1}, 0); !errors.Is(err, ErrLengthMismatch) {
		t.Errorf("error = %v, want ErrLengthMismatch", err)
	}
}

func TestPredictPropagatesInfinity(t *testing.T) {
	got, err := Predict([]float64{0.5}, []float64{math.Inf(-1)}, 1)
	if err != nil || !math.IsInf(got, -1) {
		t.Errorf("Predict = %v, want -Inf", got)
	}
}
