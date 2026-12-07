package model

import (
	"math"
	"testing"
)

func TestSign(t *testing.T) {
	// A slice, not a map: +0 and -0 are the same map key.
	tests := []struct {
		in   float64
		want int
	}{
		{1e-300, 1},
		{-1e-300, -1},
		{0, 0},
		{math.Copysign(0, -1), 0},
		{math.Inf(1), 1},
		{math.Inf(-1), -1},
	}
	for _, tt := range tests {
		if got := Sign(tt.in); got != tt.want {
			t.Errorf("Sign(%v) = %d, want %d", tt.in, got, tt.want)
		}
	}
}
