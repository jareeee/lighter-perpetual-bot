package strategy

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// validDoc is a valid strategy file with dummy numbers. Tests break it one
// fragment at a time.
const validDoc = `{
  "schema_version": 1,
  "name": "dummy-test",
  "symbol": "ETHUSDT",
  "interval": "12h",
  "candle_start_hour_utc": 16,
  "decision_hours_utc": [4, 16],
  "min_history_candles": 4,
  "features": [{"type": "close_log_return", "lag": 1}, {"type": "close_log_return", "lag": 3}],
  "model": {"type": "linear", "weights": [0.5, -1.25e-1], "bias": -0.0},
  "signal": {"type": "sign"},
  "metadata": {
    "trained_at": "2026-01-01T00:00:00Z",
    "source_model_file": "dummy.pth",
    "source_model_sha256": "0000000000000000000000000000000000000000000000000000000000000000"
  }
}`

func TestParseValid(t *testing.T) {
	got, err := Parse([]byte(validDoc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := Strategy{
		SchemaVersion:      1,
		Name:               "dummy-test",
		Symbol:             "ETHUSDT",
		Interval:           "12h",
		CandleStartHourUTC: 16,
		DecisionHoursUTC:   []int{4, 16},
		MinHistoryCandles:  4,
		Features:           []Feature{{"close_log_return", 1}, {"close_log_return", 3}},
		Model:              Model{Type: "linear", Weights: []float64{0.5, -0.125}, Bias: 0},
		Signal:             Signal{Type: "sign"},
		Metadata: Metadata{
			TrainedAt:         "2026-01-01T00:00:00Z",
			SourceModelFile:   "dummy.pth",
			SourceModelSHA256: strings.Repeat("0", 64),
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseRejects(t *testing.T) {
	// Each case replaces one fragment of validDoc. Duplicate keys and NaN
	// literals are rejected earlier, by strictjson.Parse (see internal/strictjson/tree_test.go).
	tests := []struct{ name, old, new string }{
		{"unknown top-level field", `"schema_version": 1,`, `"schema_version": 1, "leverage": 3,`},
		{"missing top-level field", `"symbol": "ETHUSDT",`, ``},
		{"unknown feature field", `"lag": 1}`, `"lag": 1, "scale": 2}`},
		{"missing feature field", `{"type": "close_log_return", "lag": 3}`, `{"type": "close_log_return"}`},
		{"unknown model field", `"bias": -0.0}`, `"bias": -0.0, "intercept": 0}`},
		{"missing model field", `, "bias": -0.0}`, `}`},
		{"unknown signal field", `{"type": "sign"}`, `{"type": "sign", "threshold": 0}`},
		{"missing metadata field", `"source_model_file": "dummy.pth",`, ``},
		{"integer written as float", `"candle_start_hour_utc": 16`, `"candle_start_hour_utc": 16.0`},
		{"integer with exponent", `"candle_start_hour_utc": 16`, `"candle_start_hour_utc": 1.6e1`},
		{"integer as string", `"candle_start_hour_utc": 16`, `"candle_start_hour_utc": "16"`},
		{"integer as boolean", `"schema_version": 1`, `"schema_version": true`},
		{"integer overflows int", `"lag": 1}`, `"lag": 99999999999999999999999}`},
		{"decision hour as float", `[4, 16]`, `[4.0, 16]`},
		{"weight overflows float64", `[0.5, -1.25e-1]`, `[1e400, -1.25e-1]`},
		{"weight as string", `[0.5, -1.25e-1]`, `["0.5", -1.25e-1]`},
		{"bias null", `"bias": -0.0`, `"bias": null`},
		{"features not an array", `[{"type": "close_log_return", "lag": 1}, {"type": "close_log_return", "lag": 3}]`, `{"type": "close_log_return", "lag": 1}`},
		{"signal not an object", `"signal": {"type": "sign"}`, `"signal": "sign"`},
		{"name not a string", `"name": "dummy-test"`, `"name": 7`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(validDoc, tt.old) {
				t.Fatalf("fragment %q not in validDoc", tt.old)
			}
			assertInvalid(t, strings.Replace(validDoc, tt.old, tt.new, 1))
		})
	}
}

func TestParseRejectsNonObjectRoot(t *testing.T) {
	// Syntax errors, duplicate keys and trailing data are covered by the
	// strictjson tests; here the document is valid JSON but not an object.
	assertInvalid(t, `[`+validDoc+`]`)
}

func TestParseKeepsStrictJSONReason(t *testing.T) {
	_, err := Parse([]byte(`{"name": "a", "name": "b"}`))
	var inv *InvalidError
	if !errors.As(err, &inv) || inv.Reason != `top level: duplicate key "name"` {
		t.Errorf("error = %v, want *InvalidError with the strictjson reason", err)
	}
}

func TestParseErrorOmitsValues(t *testing.T) {
	doc := strings.Replace(validDoc, `[0.5, -1.25e-1]`, `[0.5, "0.987654321"]`, 1)
	_, err := Parse([]byte(doc))
	if err == nil || strings.Contains(err.Error(), "0.987654321") {
		t.Errorf("error = %v, want a rejection that does not quote the value", err)
	}
	if !strings.Contains(err.Error(), "model.weights[1]") {
		t.Errorf("error = %v, want it to name the field path", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(validDoc))
	f.Add([]byte(`{"a": [1, {"b": null}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := Parse(data)
		var inv *InvalidError
		if err != nil && !errors.As(err, &inv) {
			t.Fatalf("error %v is not an *InvalidError", err)
		}
	})
}

func assertInvalid(t *testing.T, doc string) {
	t.Helper()
	_, err := Parse([]byte(doc))
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("Parse error = %v, want *InvalidError", err)
	}
	if inv.Code() != CodeInvalidStrategy {
		t.Errorf("Code() = %q, want %q", inv.Code(), CodeInvalidStrategy)
	}
}
