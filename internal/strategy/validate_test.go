package strategy

import (
	"errors"
	"strings"
	"testing"
)

// edit applies (old, new) fragment pairs to validDoc, failing the test if a
// fragment is not found.
func edit(t *testing.T, pairs ...string) string {
	t.Helper()
	doc := validDoc
	for i := 0; i+1 < len(pairs); i += 2 {
		if !strings.Contains(doc, pairs[i]) {
			t.Fatalf("fragment %q not in validDoc", pairs[i])
		}
		doc = strings.Replace(doc, pairs[i], pairs[i+1], 1)
	}
	return doc
}

func TestValidateRejects(t *testing.T) {
	// Each case breaks one rule from CONTRACT.md "Validation rules". The
	// reason is checked too, so a case cannot pass because another rule
	// fired first.
	const start, hours, lag1, lag3 = `"candle_start_hour_utc": 16`, `[4, 16]`, `"lag": 1}`, `"lag": 3}`
	const weights, trained, sha = `[0.5, -1.25e-1]`, `"2026-01-01T00:00:00Z"`, `"0000000000000000000000000000000000000000000000000000000000000000"`
	tests := []struct {
		name   string
		edits  []string
		reason string
	}{
		{"schema_version not 1", []string{`"schema_version": 1`, `"schema_version": 2`}, "schema_version: must be 1"},
		{"name empty", []string{`"dummy-test"`, `""`}, "name: must be a non-empty string"},
		{"symbol empty", []string{`"ETHUSDT"`, `""`}, "symbol: must be a non-empty string"},
		{"interval not 12h", []string{`"12h"`, `"4h"`}, "interval: must be"},
		{"start hour above 23", []string{start, `"candle_start_hour_utc": 24`}, "candle_start_hour_utc: must be in 0..23"},
		{"start hour negative", []string{start, `"candle_start_hour_utc": -1`}, "candle_start_hour_utc: must be in 0..23"},
		{"decision hours descending", []string{hours, `[16, 4]`}, "decision_hours_utc: must be"},
		{"decision hours wrong pair", []string{hours, `[3, 15]`}, "decision_hours_utc: must be"},
		{"decision hours one entry", []string{hours, `[16]`}, "decision_hours_utc: must be"},
		{"decision hours three entries", []string{hours, `[4, 16, 4]`}, "decision_hours_utc: must be"},
		{"features empty", []string{`[{"type": "close_log_return", "lag": 1}, {"type": "close_log_return", "lag": 3}]`, `[]`}, "features: must be a non-empty list"},
		{"feature type unknown", []string{`{"type": "close_log_return", "lag": 3}`, `{"type": "open_log_return", "lag": 3}`}, "features[1].type: must be"},
		{"lag zero", []string{lag1, `"lag": 0}`}, "features[0].lag: must be >= 1"},
		{"lag negative", []string{lag1, `"lag": -2}`}, "features[0].lag: must be >= 1"},
		{"lag repeated", []string{lag3, `"lag": 1}`}, "features[1].lag: repeats the lag"},
		{"min history equals max lag", []string{`"min_history_candles": 4`, `"min_history_candles": 3`}, "min_history_candles: must be >= max(lag) + 1"},
		{"model type not linear", []string{`"linear"`, `"logistic"`}, "model.type: must be"},
		{"too few weights", []string{weights, `[0.5]`}, "model.weights: must have one weight per feature"},
		{"too many weights", []string{weights, `[0.5, -1.25e-1, 2]`}, "model.weights: must have one weight per feature"},
		{"signal type not sign", []string{`"sign"`, `"threshold"`}, "signal.type: must be"},
		{"trained_at year 0", []string{trained, `"0000-01-01T00:00:00Z"`}, "metadata.trained_at: must be"},
		{"trained_at not a leap year", []string{trained, `"2026-02-29T00:00:00Z"`}, "metadata.trained_at: must be"},
		{"trained_at day 30 of February", []string{trained, `"2024-02-30T00:00:00Z"`}, "metadata.trained_at: must be"},
		{"trained_at hour 24", []string{trained, `"2026-01-01T24:00:00Z"`}, "metadata.trained_at: must be"},
		{"trained_at leap second", []string{trained, `"2016-12-31T23:59:60Z"`}, "metadata.trained_at: must be"},
		{"trained_at fractional seconds", []string{trained, `"2026-01-01T00:00:00.5Z"`}, "metadata.trained_at: must be"},
		{"trained_at offset not Z", []string{trained, `"2026-01-01T00:00:00+00:00"`}, "metadata.trained_at: must be"},
		{"trained_at date only", []string{trained, `"2026-01-01"`}, "metadata.trained_at: must be"},
		{"source_model_file empty", []string{`"dummy.pth"`, `""`}, "metadata.source_model_file: must be a non-empty string"},
		{"sha256 uppercase", []string{sha, `"` + strings.Repeat("A", 64) + `"`}, "metadata.source_model_sha256: must be"},
		{"sha256 too short", []string{sha, `"` + strings.Repeat("0", 63) + `"`}, "metadata.source_model_sha256: must be"},
		{"sha256 too long", []string{sha, `"` + strings.Repeat("0", 65) + `"`}, "metadata.source_model_sha256: must be"},
		{"sha256 not hex", []string{sha, `"` + strings.Repeat("g", 64) + `"`}, "metadata.source_model_sha256: must be"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := invalidReason(t, edit(t, tt.edits...)); !strings.Contains(got, tt.reason) {
				t.Errorf("reason = %q, want it to contain %q", got, tt.reason)
			}
		})
	}
}

func TestValidateAccepts(t *testing.T) {
	const start, hours = `"candle_start_hour_utc": 16`, `[4, 16]`
	tests := []struct {
		name  string
		edits []string
	}{
		{"start hour 0", []string{start, `"candle_start_hour_utc": 0`, hours, `[0, 12]`}},
		{"start hour 12 wraps to the same pair", []string{start, `"candle_start_hour_utc": 12`, hours, `[0, 12]`}},
		{"start hour 6", []string{start, `"candle_start_hour_utc": 6`, hours, `[6, 18]`}},
		{"start hour 23", []string{start, `"candle_start_hour_utc": 23`, hours, `[11, 23]`}},
		{"leap day", []string{`"2026-01-01T00:00:00Z"`, `"2024-02-29T00:00:00Z"`}},
		{"year 1", []string{`"2026-01-01T00:00:00Z"`, `"0001-01-01T23:59:59Z"`}},
		{"integer weight", []string{`[0.5, -1.25e-1]`, `[1, -1.25e-1]`}},
		{"blank but non-empty name", []string{`"dummy-test"`, `" "`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Parse([]byte(edit(t, tt.edits...))); err != nil {
				t.Errorf("Parse: %v", err)
			}
		})
	}
}

func TestValidateReasonOmitsStrategyShape(t *testing.T) {
	// A reason must not reveal lags or the feature count of a strategy.
	dupLag := invalidReason(t, edit(t, `"lag": 1}`, `"lag": 7}`, `"lag": 3}`, `"lag": 7}`, `"min_history_candles": 4`, `"min_history_candles": 8`))
	if strings.Contains(dupLag, "7") {
		t.Errorf("repeated-lag reason %q quotes the lag", dupLag)
	}
	count := invalidReason(t, edit(t, `[0.5, -1.25e-1]`, `[0.5, -1.25e-1, 2, 3, 4]`))
	if strings.ContainsAny(count, "0123456789") {
		t.Errorf("weight-count reason %q contains a number", count)
	}
}

func invalidReason(t *testing.T, doc string) string {
	t.Helper()
	_, err := Parse([]byte(doc))
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("Parse error = %v, want *InvalidError", err)
	}
	return inv.Reason
}
