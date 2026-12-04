package strategy

import (
	"regexp"
	"time"
)

var (
	utcPattern    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
	sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// validate applies the value rules of CONTRACT.md "Validation rules" to a
// decoded strategy and returns the first broken one. Reasons name the rule
// and the field path only: no values, counts or lags, since those would
// reveal the secret strategy's shape.
func validate(s *Strategy) error {
	if s.SchemaVersion != 1 {
		return invalid("schema_version: must be 1")
	}
	if s.Name == "" {
		return invalid("name: must be a non-empty string")
	}
	if s.Symbol == "" {
		return invalid("symbol: must be a non-empty string")
	}
	if s.Interval != "12h" {
		return invalid(`interval: must be "12h"`)
	}
	// The range is checked before the pair, so an out-of-range start is
	// reported as such and not as a wrong pair.
	start := s.CandleStartHourUTC
	if start < 0 || start > 23 {
		return invalid("candle_start_hour_utc: must be in 0..23")
	}
	lo, hi := start, (start+12)%24
	if lo > hi {
		lo, hi = hi, lo
	}
	if h := s.DecisionHoursUTC; len(h) != 2 || h[0] != lo || h[1] != hi {
		return invalid("decision_hours_utc: must be the ascending pair of candle_start_hour_utc and 12 hours later")
	}

	if len(s.Features) == 0 {
		return invalid("features: must be a non-empty list")
	}
	seen := make(map[int]bool, len(s.Features))
	maxLag := 0
	for i, f := range s.Features {
		p := index("features", i)
		if f.Type != "close_log_return" {
			return invalid(`%s: must be "close_log_return"`, join(p, "type"))
		}
		if f.Lag < 1 {
			return invalid("%s: must be >= 1", join(p, "lag"))
		}
		if seen[f.Lag] {
			return invalid("%s: repeats the lag of an earlier feature", join(p, "lag"))
		}
		seen[f.Lag] = true
		maxLag = max(maxLag, f.Lag)
	}
	// Written as <= maxLag rather than < maxLag+1, which could overflow.
	if s.MinHistoryCandles <= maxLag {
		return invalid("min_history_candles: must be >= max(lag) + 1")
	}

	if s.Model.Type != "linear" {
		return invalid(`model.type: must be "linear"`)
	}
	if len(s.Model.Weights) != len(s.Features) {
		return invalid("model.weights: must have one weight per feature")
	}
	if s.Signal.Type != "sign" {
		return invalid(`signal.type: must be "sign"`)
	}

	if !validUTC(s.Metadata.TrainedAt) {
		return invalid("metadata.trained_at: must be a valid UTC time formatted YYYY-MM-DDTHH:MM:SSZ")
	}
	if s.Metadata.SourceModelFile == "" {
		return invalid("metadata.source_model_file: must be a non-empty string")
	}
	if !sha256Pattern.MatchString(s.Metadata.SourceModelSHA256) {
		return invalid("metadata.source_model_sha256: must be 64 lowercase hex characters")
	}
	return nil
}

// validUTC reports whether v is YYYY-MM-DDTHH:MM:SSZ and a real time. The
// pattern comes first because time.Parse alone accepts fractional seconds.
// Year 0 is rejected to match the Python reference, whose datetime starts
// at year 1.
func validUTC(v string) bool {
	if !utcPattern.MatchString(v) {
		return false
	}
	t, err := time.Parse("2006-01-02T15:04:05Z", v)
	return err == nil && t.Year() >= 1
}
