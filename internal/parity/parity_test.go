package parity

import (
	"fmt"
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

// describe names the failing fields and their differences, never the
// values: the same check on a real fixture must not print strategy output.
func describe(r Result) string {
	s := r.Name + ":"
	for _, m := range r.Mismatches {
		s += fmt.Sprintf(" %s (diff %g)", m.Field, m.Diff)
	}
	return s
}

func TestDummyParity(t *testing.T) {
	for example, fixture := range map[string]string{
		"strategy.example.json":      "parity-dummy-v1.json",
		"strategy-flat.example.json": "parity-dummy-flat-v1.json",
	} {
		t.Run(fixture, func(t *testing.T) {
			s, fx := loadPair(t, example, fixture)
			report := Run(s, fx)
			if report.Total() != len(fx.Cases)+len(fx.ErrorCases) {
				t.Fatalf("%d results for %d cases", report.Total(), len(fx.Cases)+len(fx.ErrorCases))
			}
			for _, r := range report.Results {
				if !r.Pass() {
					t.Error(describe(r))
				}
			}
			if report.Passed() != report.Total() {
				t.Errorf("passed %d/%d", report.Passed(), report.Total())
			}
		})
	}
}

func TestRunReportsMismatches(t *testing.T) {
	s, fx := loadPair(t, "strategy.example.json", "parity-dummy-v1.json")
	c, e := fx.Cases[0], fx.ErrorCases[0]
	c.ExpectedDirection = -c.ExpectedDirection
	c.ExpectedPrediction += 1e-11 // beyond the tolerance
	c.ExpectedFeatures = append([]float64{math.NaN()}, c.ExpectedFeatures[1:]...)
	e.ExpectedError = "gap"
	results := Run(s, Fixture{Cases: []Case{c}, ErrorCases: []ErrorCase{e}}).Results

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
	if r := Run(s, Fixture{Cases: []Case{c}}).Results[0]; !r.Pass() {
		t.Errorf("%s, want a pass within %g", describe(r), Tolerance)
	}
}

func TestRunInvalid(t *testing.T) {
	fx, err := ParseInvalidFixture(readFile(t, filepath.Join("testdata", "invalid-dummy-v1.json")))
	if err != nil {
		t.Fatal(err)
	}
	if r := RunInvalid(fx); r.Passed() != r.Total() || r.Total() != len(fx.Cases) {
		t.Errorf("passed %d/%d of %d cases", r.Passed(), r.Total(), len(fx.Cases))
	}
	valid := InvalidFixture{Cases: []InvalidCase{{Name: "valid", Document: string(readFile(t, filepath.Join("..", "..", "examples", "strategy.example.json"))), ExpectedError: strategy.CodeInvalidStrategy}}}
	r := RunInvalid(valid).Results[0]
	if r.Pass() || r.Mismatches[0].Got != "none" {
		t.Errorf("%s, want a mismatch: the document is valid", describe(r))
	}
}
