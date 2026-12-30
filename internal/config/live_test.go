package config

import (
	"maps"
	"strings"
	"testing"
)

var shadowVars = map[string]string{
	"LIVE_LEVERAGE": "2.5", "LIVE_MARGIN_FRACTION": "0.5", "LIVE_MAX_POSITION": "777", "LIVE_MIN_EQUITY": "123",
	"LIVE_SLIPPAGE": "0.003", "LIVE_CLOSE_SLIPPAGE": "0.03", "SHADOW_INITIAL_EQUITY": "1234.5",
}

func shadowEnv(set map[string]string) func(string) string {
	vars := maps.Clone(shadowVars)
	maps.Copy(vars, set)
	return func(name string) string { return vars[name] }
}

func TestShadowFromEnv(t *testing.T) {
	want := Shadow{Live: Live{2.5, 0.5, 777, 123, 0.003, 0.03}, AccountID: "shadow-eth", InitialEquity: 1234.5}
	if got, err := ShadowFromEnv(shadowEnv(nil)); err != nil || got != want {
		t.Errorf("ShadowFromEnv = %+v, %v; want %+v", got, err, want)
	}
	// The upper limits, and the same slippage for both.
	want = Shadow{Live: Live{2.5, 1, 777, 123, 0.1, 0.1}, AccountID: "dummy-2", InitialEquity: 1234.5}
	got, err := ShadowFromEnv(shadowEnv(map[string]string{
		"LIVE_MARGIN_FRACTION": "1", "LIVE_SLIPPAGE": "0.1", "LIVE_CLOSE_SLIPPAGE": "0.1", "SHADOW_ACCOUNT_ID": "dummy-2"}))
	if err != nil || got != want {
		t.Errorf("ShadowFromEnv = %+v, %v; want %+v", got, err, want)
	}
}

// A live setting that is missing must never come from paper's.
func TestShadowFromEnvNeedsEverySetting(t *testing.T) {
	paper := map[string]string{"PAPER_INITIAL_CAPITAL": "1234.5", "PAPER_LEVERAGE": "2.5", "PAPER_MARGIN_FRACTION": "0.5"}
	_, err := ShadowFromEnv(func(name string) string { return paper[name] })
	if err == nil {
		t.Fatal("no error without any setting")
	}
	for name := range shadowVars {
		if !strings.Contains(err.Error(), name+" is not set") {
			t.Errorf("error = %q, want %s in it", err, name)
		}
	}
}

func TestShadowFromEnvRejects(t *testing.T) {
	tests := []struct {
		name   string
		values []string
	}{
		{"LIVE_LEVERAGE", []string{"0", "-2", "NaN", "7x"}},
		{"LIVE_MARGIN_FRACTION", []string{"0", "1.01", "50"}},
		{"LIVE_MAX_POSITION", []string{"0", "Inf", "7e3"}},
		{"LIVE_MIN_EQUITY", []string{"0", "-77"}},
		{"LIVE_SLIPPAGE", []string{"0", "0.11", "77"}},
		{"LIVE_CLOSE_SLIPPAGE", []string{"0", "0.11", "0.0029"}},
		{"SHADOW_ACCOUNT_ID", []string{"Shadow", "shadow_eth"}},
		{"SHADOW_INITIAL_EQUITY", []string{"0", "123", "122.9"}},
	}
	for _, tt := range tests {
		for _, value := range tt.values {
			t.Run(tt.name+"="+value, func(t *testing.T) {
				got, err := ShadowFromEnv(shadowEnv(map[string]string{tt.name: value}))
				if err == nil || got != (Shadow{}) {
					t.Fatalf("ShadowFromEnv = %+v, %v; want an error and no settings", got, err)
				}
				if text := err.Error(); !strings.Contains(text, tt.name) || len(value) > 1 && strings.Contains(text, value) {
					t.Errorf("error = %q, want %s in it and not the value", text, tt.name)
				}
			})
		}
	}
}
