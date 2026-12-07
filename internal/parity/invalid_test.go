package parity

import (
	"errors"
	"strings"
	"testing"

	"github.com/jareeee/lighter-perpetual-bot/internal/strictjson"
)

const validInvalidFixture = `{
  "schema_version": 1,
  "strategy_sha256": "` + zeroSHA + `",
  "cases": [{"name": "nan-weight", "document": "{\"model\": NaN}", "expected_error": "invalid_strategy"}]
}`

func TestParseInvalidFixtureValid(t *testing.T) {
	got, err := ParseInvalidFixture([]byte(validInvalidFixture))
	if err != nil {
		t.Fatalf("ParseInvalidFixture: %v", err)
	}
	want := InvalidCase{Name: "nan-weight", Document: `{"model": NaN}`, ExpectedError: "invalid_strategy"}
	if got.StrategySHA256 != zeroSHA || len(got.Cases) != 1 || got.Cases[0] != want {
		t.Errorf("ParseInvalidFixture = %+v, want one case %+v with the raw document text", got, want)
	}
}

func TestParseInvalidFixtureRejects(t *testing.T) {
	const oneCase = `[{"name": "nan-weight", "document": "{\"model\": NaN}", "expected_error": "invalid_strategy"}]`
	tests := []struct{ name, old, new, reason string }{
		{"unknown top-level field", `"schema_version": 1,`, `"schema_version": 1, "error_cases": [],`, `unknown field "error_cases"`},
		{"schema_version not 1", `"schema_version": 1`, `"schema_version": 2`, "schema_version: must be 1"},
		{"sha256 too short", zeroSHA, zeroSHA[1:], "strategy_sha256: must be"},
		{"unknown case field", `"expected_error": "invalid_strategy"}`, `"expected_error": "invalid_strategy", "reason": "x"}`, `cases[0]: unknown field "reason"`},
		{"expected_error not invalid_strategy", `"expected_error": "invalid_strategy"`, `"expected_error": "gap"`, "cases[0].expected_error: must be invalid_strategy"},
		{"document not a string", `"document": "{\"model\": NaN}"`, `"document": {}`, "cases[0].document: must be a string"},
		{"empty name", `"name": "nan-weight"`, `"name": ""`, "cases[0].name: must be a non-empty string"},
		{"name repeated", oneCase, `[` + oneCase[1:len(oneCase)-1] + `, ` + oneCase[1:len(oneCase)-1] + `]`, "cases[1].name: repeats the name"},
		{"no cases", oneCase, `[]`, "top level: must have at least one case"},
		{"missing document", `"document": "{\"model\": NaN}", `, ``, `cases[0]: missing field "document"`},
		{"duplicate key", `"name": "nan-weight",`, `"name": "nan-weight", "name": "other",`, `cases[0]: duplicate key "name"`},
		{"unpaired surrogate escape", `{\"model\": NaN}`, `{\"name\": \"\udc80\"}`, "cases[0].document: must not contain U+FFFD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(validInvalidFixture, tt.old) {
				t.Fatalf("fragment %q not in validInvalidFixture", tt.old)
			}
			_, err := ParseInvalidFixture([]byte(strings.Replace(validInvalidFixture, tt.old, tt.new, 1)))
			assertReason(t, err, tt.reason)
		})
	}
}

func TestParseInvalidFixtureErrorOmitsValues(t *testing.T) {
	// Each input reaches a check that reads the value, so a reason that
	// quoted it would show up here.
	for _, tt := range []struct{ old, new string }{
		{`"expected_error": "invalid_strategy"`, `"expected_error": "gap987654321"`},
		{`{\"model\": NaN}`, `{\"name\": \"987654321\udc80\"}`},
	} {
		_, err := ParseInvalidFixture([]byte(strings.Replace(validInvalidFixture, tt.old, tt.new, 1)))
		if err == nil || strings.Contains(err.Error(), "987654321") {
			t.Errorf("error = %v, want a rejection that does not quote the value", err)
		}
	}
}

func FuzzParseInvalidFixture(f *testing.F) {
	f.Add([]byte(validInvalidFixture))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := ParseInvalidFixture(data)
		var e *strictjson.Error
		if err != nil && !errors.As(err, &e) {
			t.Fatalf("error %v is not a *strictjson.Error", err)
		}
	})
}
