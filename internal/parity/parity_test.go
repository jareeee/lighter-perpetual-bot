package parity

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

func loadPair(t *testing.T, example, fixture string) (strategy.Strategy, Fixture) {
	t.Helper()
	s, _, err := strategy.Load(filepath.Join("..", "..", "examples", example))
	if err != nil {
		t.Fatal(err)
	}
	fx, err := ParseFixture(readFile(t, filepath.Join("testdata", fixture)))
	if err != nil {
		t.Fatal(err)
	}
	return s, fx
}

func TestDummyParity(t *testing.T) {
	for example, fixture := range map[string]string{
		"strategy.example.json":      "parity-dummy-v1.json",
		"strategy-flat.example.json": "parity-dummy-flat-v1.json",
	} {
		s, fx := loadPair(t, example, fixture)
		results := Run(s, fx)
		if len(results) != len(fx.Cases)+len(fx.ErrorCases) {
			t.Fatalf("%s: %d results for %d cases", fixture, len(results), len(fx.Cases)+len(fx.ErrorCases))
		}
		for _, r := range results {
			if !r.Pass() {
				t.Errorf("%s: %s: %+v", fixture, r.Name, r.Mismatches)
			}
		}
	}
}

func TestRunReportsMismatches(t *testing.T) {
	s, fx := loadPair(t, "strategy.example.json", "parity-dummy-v1.json")
	c, e := fx.Cases[0], fx.ErrorCases[0]
	c.ExpectedDirection = -c.ExpectedDirection
	c.ExpectedPrediction += 1e-11 // beyond the tolerance
	c.ExpectedFeatures = append([]float64{math.NaN()}, c.ExpectedFeatures[1:]...)
	e.ExpectedError = "gap"
	results := Run(s, Fixture{Cases: []Case{c}, ErrorCases: []ErrorCase{e}})

	fields := map[string]bool{}
	for _, m := range results[0].Mismatches {
		fields[m.Field] = true
	}
	for _, f := range []string{"expected_direction", "expected_prediction", "expected_features[0]"} {
		if !fields[f] {
			t.Errorf("case mismatches %+v, want one for %s", results[0].Mismatches, f)
		}
	}
	if results[1].Pass() || results[1].Mismatches[0].Field != "expected_error" {
		t.Errorf("error case result = %+v, want an expected_error mismatch", results[1])
	}
}

func TestRunWithinTolerancePasses(t *testing.T) {
	s, fx := loadPair(t, "strategy.example.json", "parity-dummy-v1.json")
	c := fx.Cases[0]
	c.ExpectedPrediction += 1e-13
	if r := Run(s, Fixture{Cases: []Case{c}}); !r[0].Pass() {
		t.Errorf("result = %+v, want a pass within %g", r[0], Tolerance)
	}
}
