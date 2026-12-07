package parity

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/strictjson"
)

// Test documents are inline, not testdata files: the strategy guard rejects
// any tracked JSON whose strategy_sha256 is not a dummy example's hash.
const zeroSHA = "0000000000000000000000000000000000000000000000000000000000000000"

const validFixture = `{
  "schema_version": 1,
  "strategy_sha256": "` + zeroSHA + `",
  "cases": [
    {
      "name": "normal-a",
      "boundary": "2026-10-30T04:00:00Z",
      "candles": [{"open_time": "2026-10-29T04:00:00Z", "close": 2000.0}, {"open_time": "2026-10-29T16:00:00Z", "close": 2010.5}],
      "expected_features": [0.25, -1e-3],
      "expected_prediction": -0.5,
      "expected_direction": -1
    }
  ],
  "error_cases": [
    {"name": "too-few", "boundary": "2026-10-30T16:00:00Z", "candles": [], "expected_error": "insufficient_history"}
  ]
}`

func at(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func TestParseFixtureValid(t *testing.T) {
	got, err := ParseFixture([]byte(validFixture))
	if err != nil {
		t.Fatalf("ParseFixture: %v", err)
	}
	want := Fixture{
		StrategySHA256: zeroSHA,
		Cases: []Case{{
			Name:               "normal-a",
			Boundary:           at("2026-10-30T04:00:00Z"),
			Candles:            []Candle{{OpenTime: at("2026-10-29T04:00:00Z"), Close: 2000}, {OpenTime: at("2026-10-29T16:00:00Z"), Close: 2010.5}},
			ExpectedFeatures:   []float64{0.25, -0.001},
			ExpectedPrediction: -0.5,
			ExpectedDirection:  -1,
		}},
		ErrorCases: []ErrorCase{{Name: "too-few", Boundary: at("2026-10-30T16:00:00Z"), ExpectedError: "insufficient_history"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseFixture =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseFixtureRejects(t *testing.T) {
	tests := []struct{ name, old, new, reason string }{
		{"unknown top-level field", `"schema_version": 1,`, `"schema_version": 1, "note": "x",`, `unknown field "note"`},
		{"missing error_cases", `,
  "error_cases": [
    {"name": "too-few", "boundary": "2026-10-30T16:00:00Z", "candles": [], "expected_error": "insufficient_history"}
  ]`, ``, `missing field "error_cases"`},
		{"schema_version not 1", `"schema_version": 1`, `"schema_version": 2`, "schema_version: must be 1"},
		{"sha256 uppercase", zeroSHA, strings.Repeat("A", 64), "strategy_sha256: must be"},
		{"unknown candle field", `"close": 2000.0}`, `"close": 2000.0, "volume": 1}`, `cases[0].candles[0]: unknown field "volume"`},
		{"boundary fractional seconds", `"2026-10-30T04:00:00Z"`, `"2026-10-30T04:00:00.5Z"`, "cases[0].boundary: must be a valid UTC time"},
		{"open_time with offset", `"2026-10-29T16:00:00Z"`, `"2026-10-29T16:00:00+00:00"`, "cases[0].candles[1].open_time: must be"},
		{"close overflows", `2010.5`, `1e400`, "cases[0].candles[1].close: must be a finite number"},
		{"feature as string", `[0.25, -1e-3]`, `[0.25, "x"]`, "cases[0].expected_features[1]: must be a number"},
		{"direction out of range", `"expected_direction": -1`, `"expected_direction": 2`, "cases[0].expected_direction: must be -1, 0 or 1"},
		{"direction as float", `"expected_direction": -1`, `"expected_direction": -1.0`, "cases[0].expected_direction: must be an integer"},
		{"empty expected_error", `"expected_error": "insufficient_history"`, `"expected_error": ""`, "error_cases[0].expected_error: must be a non-empty string"},
		{"empty name", `"name": "normal-a"`, `"name": ""`, "cases[0].name: must be a non-empty string"},
		{"name repeated across lists", `"name": "too-few"`, `"name": "normal-a"`, "error_cases[0].name: repeats the name"},
		{"duplicate key", `"expected_prediction": -0.5,`, `"expected_prediction": -0.5, "expected_prediction": 0,`, "duplicate key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(validFixture, tt.old) {
				t.Fatalf("fragment %q not in validFixture", tt.old)
			}
			_, err := ParseFixture([]byte(strings.Replace(validFixture, tt.old, tt.new, 1)))
			assertReason(t, err, tt.reason)
		})
	}
}

func TestParseFixtureRejectsNoCases(t *testing.T) {
	doc := `{"schema_version": 1, "strategy_sha256": "` + zeroSHA + `", "cases": [], "error_cases": []}`
	_, err := ParseFixture([]byte(doc))
	assertReason(t, err, "top level: must have at least one case")
}

func TestParseFixtureErrorOmitsValues(t *testing.T) {
	doc := strings.Replace(validFixture, `"close": 2010.5`, `"close": "2010.987654321"`, 1)
	_, err := ParseFixture([]byte(doc))
	if err == nil || strings.Contains(err.Error(), "987654321") {
		t.Errorf("error = %v, want a rejection that does not quote the value", err)
	}
}

func FuzzParseFixture(f *testing.F) {
	f.Add([]byte(validFixture))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := ParseFixture(data)
		var e *strictjson.Error
		if err != nil && !errors.As(err, &e) {
			t.Fatalf("error %v is not a *strictjson.Error", err)
		}
	})
}

func assertReason(t *testing.T, err error, reason string) {
	t.Helper()
	var e *strictjson.Error
	if !errors.As(err, &e) {
		t.Fatalf("error = %v, want *strictjson.Error", err)
	}
	if !strings.Contains(e.Reason, reason) {
		t.Errorf("reason = %q, want it to contain %q", e.Reason, reason)
	}
}
