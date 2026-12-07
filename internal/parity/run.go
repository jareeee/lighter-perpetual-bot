package parity

import (
	"errors"
	"math"
	"strconv"

	"github.com/jareeee/lighter-perpetual-bot/internal/evaluate"
	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// Tolerance is the absolute tolerance for features and the prediction
// (CONTRACT.md, "Comparing results"): math libraries differ by an ulp.
const Tolerance = 1e-12

// Mismatch is one field of a case that did not match. For a Numeric field
// Diff is the absolute difference (NaN if either side is NaN). Want and Got
// hold the values; they come from the strategy, so print them only when
// asked.
type Mismatch struct {
	Field     string
	Numeric   bool
	Diff      float64
	Want, Got string
}

// Result is the outcome of one case.
type Result struct {
	Name       string
	Mismatches []Mismatch
}

// Pass reports whether every field of the case matched.
func (r Result) Pass() bool { return len(r.Mismatches) == 0 }

// Report holds the result of every case of one fixture, normal cases
// first, then error cases, each in fixture order.
type Report struct {
	Results []Result
}

// Passed counts the cases that passed.
func (r Report) Passed() int {
	n := 0
	for _, res := range r.Results {
		if res.Pass() {
			n++
		}
	}
	return n
}

// Total counts the cases.
func (r Report) Total() int { return len(r.Results) }

// Run evaluates every case of a fixture against s and compares the results:
// direction and error codes exactly, features and prediction within
// Tolerance. The caller checks the fixture's strategy_sha256 first.
func Run(s strategy.Strategy, fx Fixture) Report {
	var out []Result
	for _, c := range fx.Cases {
		r := Result{Name: c.Name}
		got, err := evaluate.Evaluate(s, c.Boundary, c.Candles)
		if err != nil {
			r.mismatch("expected_error", "none", code(err))
			out = append(out, r)
			continue
		}
		if len(got.Features) != len(c.ExpectedFeatures) {
			r.mismatch("expected_features.length", strconv.Itoa(len(c.ExpectedFeatures)), strconv.Itoa(len(got.Features)))
		} else {
			for j, want := range c.ExpectedFeatures {
				r.number(index("expected_features", j), want, got.Features[j])
			}
		}
		r.number("expected_prediction", c.ExpectedPrediction, got.Prediction)
		if got.Direction != c.ExpectedDirection {
			r.mismatch("expected_direction", strconv.Itoa(c.ExpectedDirection), strconv.Itoa(got.Direction))
		}
		out = append(out, r)
	}
	for _, c := range fx.ErrorCases {
		r := Result{Name: c.Name}
		_, err := evaluate.Evaluate(s, c.Boundary, c.Candles)
		if got := code(err); got != c.ExpectedError {
			r.mismatch("expected_error", c.ExpectedError, got)
		}
		out = append(out, r)
	}
	return Report{Results: out}
}

func (r *Result) mismatch(field, want, got string) {
	r.Mismatches = append(r.Mismatches, Mismatch{Field: field, Diff: math.NaN(), Want: want, Got: got})
}

func (r *Result) number(field string, want, got float64) {
	// Written as !(d <= tol) so a NaN difference is a mismatch.
	if d := math.Abs(got - want); !(d <= Tolerance) {
		r.Mismatches = append(r.Mismatches, Mismatch{Field: field, Numeric: true, Diff: d, Want: format(want), Got: format(got)})
	}
}

// code is the input error code of err, "none" for nil, or "error" for an
// error that is not an *evaluate.InputError.
func code(err error) string {
	if err == nil {
		return "none"
	}
	var ie *evaluate.InputError
	if errors.As(err, &ie) {
		return ie.Code
	}
	return "error"
}

func format(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

func index(field string, i int) string { return field + "[" + strconv.Itoa(i) + "]" }

// RunInvalid parses every document of an invalid strategy fixture; a case
// passes when strategy.Parse rejects it with the expected code. Want and
// Got are error codes, never document text.
func RunInvalid(fx InvalidFixture) Report {
	var out []Result
	for _, c := range fx.Cases {
		r := Result{Name: c.Name}
		got := "none"
		var inv *strategy.InvalidError
		if _, err := strategy.Parse([]byte(c.Document)); errors.As(err, &inv) {
			got = inv.Code()
		} else if err != nil {
			got = "error"
		}
		if got != c.ExpectedError {
			r.mismatch("expected_error", c.ExpectedError, got)
		}
		out = append(out, r)
	}
	return Report{Results: out}
}
