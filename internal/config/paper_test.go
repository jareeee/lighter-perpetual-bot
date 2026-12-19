package config

import (
	"maps"
	"strings"
	"testing"
)

// env returns a getenv with valid dummy settings, changed by set.
func env(set map[string]string) func(string) string {
	vars := map[string]string{"PAPER_INITIAL_CAPITAL": "1234.5", "PAPER_LEVERAGE": "2.5"}
	maps.Copy(vars, set)
	return func(name string) string { return vars[name] }
}

func TestPaperFromEnv(t *testing.T) {
	long := strings.Repeat("a", 64)
	tests := []struct {
		name string
		set  map[string]string
		want Paper
	}{
		{"defaults", nil, Paper{"paper-eth", 1234.5, 2.5, 1, 0}},
		{"all set", map[string]string{
			"PAPER_ACCOUNT_ID":      "dummy-2",
			"PAPER_INITIAL_CAPITAL": "777",
			"PAPER_LEVERAGE":        "0.5",
			"PAPER_MARGIN_FRACTION": "0.25",
			"PAPER_FEE_RATE":        "0.0001",
		}, Paper{"dummy-2", 777, 0.5, 0.25, 0.0001}},
		{"upper limits", map[string]string{
			"PAPER_ACCOUNT_ID":      long,
			"PAPER_MARGIN_FRACTION": "1",
			"PAPER_FEE_RATE":        "0.01",
		}, Paper{long, 1234.5, 2.5, 1, 0.01}},
		{"fee rate 0", map[string]string{"PAPER_FEE_RATE": "0"}, Paper{"paper-eth", 1234.5, 2.5, 1, 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PaperFromEnv(env(tt.set))
			if err != nil || got != tt.want {
				t.Errorf("PaperFromEnv = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestPaperFromEnvRejects(t *testing.T) {
	huge := strings.Repeat("9", 400) // past the largest float64
	// None of these is a number the setting could hold.
	notNumbers := []string{
		"NaN", "Inf", "+Inf", "infinity", "-7.25", "+0.007", "abc", "0x1p-9", "0_0.007", "7e-3",
		".007", "0,007", " 0.007", "0.007 ", "0.007\n", " ", huge,
	}
	tests := []struct {
		name   string
		values []string
	}{
		{"PAPER_ACCOUNT_ID", []string{"Paper", "paper_eth", "paper eth", " paper", "paper\n", "papér", strings.Repeat("b", 65)}},
		{"PAPER_INITIAL_CAPITAL", append([]string{"", "0", "0.000"}, notNumbers...)},
		{"PAPER_LEVERAGE", append([]string{"", "0", "0.000"}, notNumbers...)},
		{"PAPER_MARGIN_FRACTION", append([]string{"0", "0.000", "1.0001", "73"}, notNumbers...)},
		{"PAPER_FEE_RATE", append([]string{"0.0101", "73"}, notNumbers...)},
	}
	for _, tt := range tests {
		for _, value := range tt.values {
			t.Run(tt.name+"="+value, func(t *testing.T) {
				got, err := PaperFromEnv(env(map[string]string{tt.name: value}))
				if err == nil || got != (Paper{}) {
					t.Fatalf("PaperFromEnv = %+v, %v; want an error and no settings", got, err)
				}
				text := err.Error()
				if strings.Count(text, "PAPER_") != 1 || !strings.Contains(text, tt.name) {
					t.Errorf("error = %q, want only %s in it", text, tt.name)
				}
				if missing := strings.Contains(text, "not set"); missing != (value == "") {
					t.Errorf("error = %q for value %q", text, value)
				}
				// "0" and " " are in the fixed text of the message anyway.
				if len(value) > 1 && strings.Contains(text, value) {
					t.Errorf("error = %q shows the value", text)
				}
			})
		}
	}
}

func TestPaperFromEnvReportsEveryProblem(t *testing.T) {
	bad := map[string]string{
		"PAPER_ACCOUNT_ID":      "Dummy_Account",
		"PAPER_INITIAL_CAPITAL": "-4321.5",
		"PAPER_LEVERAGE":        "", // missing
		"PAPER_MARGIN_FRACTION": "1.75",
		"PAPER_FEE_RATE":        "0.0333",
	}
	_, err := PaperFromEnv(env(bad))
	if err == nil {
		t.Fatal("no error")
	}
	for name, value := range bad {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not name %s:\n%v", name, err)
		}
		if value != "" && strings.Contains(err.Error(), value) {
			t.Errorf("error shows the value of %s:\n%v", name, err)
		}
	}
}
