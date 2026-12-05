package strategy

import (
	"math"
	"reflect"
	"testing"
)

// The example strategies in examples/ are dummies. Fixtures and the bot's
// tests are built from them, so they must stay valid.

func loadExample(t *testing.T, name string) Strategy {
	t.Helper()
	s, _, err := Load("../../examples/" + name)
	if err != nil {
		t.Fatalf("Load %s: %v", name, err)
	}
	return s
}

func TestMainExampleIsValid(t *testing.T) {
	s := loadExample(t, "strategy.example.json")
	if s.Model.Bias == 0 {
		t.Error("bias is 0, want non-zero so a flat window still has a direction")
	}
	var pos, neg bool
	for _, w := range s.Model.Weights {
		pos = pos || w > 0
		neg = neg || w < 0
	}
	if !pos || !neg {
		t.Error("weights want both signs, so either direction can be produced")
	}
}

// The flat example differs only in name and bias: with bias +0.0, a window of
// constant closes gives a prediction of exactly 0 and direction 0.
func TestFlatExampleDiffersOnlyInNameAndBias(t *testing.T) {
	main := loadExample(t, "strategy.example.json")
	flat := loadExample(t, "strategy-flat.example.json")
	if flat.Model.Bias != 0 || math.Signbit(flat.Model.Bias) {
		t.Errorf("flat bias = %v, want +0.0", flat.Model.Bias)
	}
	if flat.Name == main.Name {
		t.Error("flat example has the same name as the main example")
	}
	flat.Name, flat.Model.Bias = main.Name, main.Model.Bias
	if !reflect.DeepEqual(flat, main) {
		t.Error("flat example differs from the main example in more than name and bias")
	}
}
