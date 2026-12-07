package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jareeee/lighter-perpetual-bot/internal/parity"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/")

// golden compares got with testdata/<name>.golden; -update rewrites it.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := read(t, path)
	if got == want {
		return
	}
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			t.Errorf("%s line %d:\n got  %q\n want %q\n(run go test ./cmd/bot -update to accept)", path, i+1, gl, wl)
			return
		}
	}
}

func tamperedFixture(t *testing.T) string {
	t.Helper()
	doc := read(t, mainFixture)
	i := strings.Index(doc, `"expected_prediction": `) + len(`"expected_prediction": `)
	j := i + strings.IndexAny(doc[i:], ",\n")
	return writeTemp(t, "parity.json", doc[:i]+"0.987654321"+doc[j:])
}

var (
	mainStrategy = filepath.Join("..", "..", "examples", "strategy.example.json")
	flatStrategy = filepath.Join("..", "..", "examples", "strategy-flat.example.json")
	mainFixture  = filepath.Join("..", "..", "internal", "parity", "testdata", "parity-dummy-v1.json")
	invalidFix   = filepath.Join("..", "..", "internal", "parity", "testdata", "invalid-dummy-v1.json")
)

func runVerify(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"verify"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func writeTemp(t *testing.T, name, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestVerifyDummyFixturesPass(t *testing.T) {
	code, stdout, stderr := runVerify(t, "--strategy", mainStrategy, "--fixture", mainFixture, "--invalid-fixture", invalidFix)
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q; want 0", code, stderr)
	}
	for _, want := range []string{"parity-dummy-v1.json 42/42", "invalid-dummy-v1.json 70/70"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
}

func TestVerifyStrategyFromEnv(t *testing.T) {
	t.Setenv("STRATEGY_PATH", mainStrategy)
	if code, _, stderr := runVerify(t, "--invalid-fixture", invalidFix); code != 0 {
		t.Errorf("exit %d, stderr %q; want 0", code, stderr)
	}
}

func TestVerifyUsageErrors(t *testing.T) {
	t.Setenv("STRATEGY_PATH", "")
	for name, args := range map[string][]string{
		"no strategy":     {"--fixture", mainFixture},
		"no fixture":      {"--strategy", mainStrategy},
		"extra argument":  {"--strategy", mainStrategy, "--fixture", mainFixture, "x"},
		"unknown flag":    {"--strategy", mainStrategy, "--show"},
		"missing file":    {"--strategy", filepath.Join(t.TempDir(), "none.json"), "--fixture", mainFixture},
		"bad fixture":     {"--strategy", mainStrategy, "--fixture", mainStrategy},
		"missing fixture": {"--strategy", mainStrategy, "--fixture", filepath.Join(t.TempDir(), "none.json")},
		"repeated flag":   {"--strategy", mainStrategy, "--fixture", mainFixture, "--fixture", mainFixture},
	} {
		if code, _, _ := runVerify(t, args...); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
}

func TestVerifyHashMismatch(t *testing.T) {
	code, stdout, stderr := runVerify(t, "--strategy", flatStrategy, "--fixture", mainFixture)
	sum := sha256.Sum256([]byte(read(t, flatStrategy)))
	full := hex.EncodeToString(sum[:])
	if code != 2 || !strings.Contains(stderr, "fixture strategy_sha256 does not match strategy file") {
		t.Fatalf("exit %d, stderr %q; want 2 and a hash mismatch", code, stderr)
	}
	if !strings.Contains(stderr, full[:12]) || strings.Contains(stderr+stdout, full) {
		t.Errorf("stderr = %q, want only the 12-character prefix of the hash", stderr)
	}
}

func TestVerifyTamperedValueFails(t *testing.T) {
	code, stdout, stderr := runVerify(t, "--strategy", mainStrategy, "--fixture", tamperedFixture(t))
	if code != 1 || !strings.Contains(stdout, "41/42") {
		t.Errorf("exit %d, stdout %q; want 1 and 41/42", code, stdout)
	}
	if strings.Contains(stdout+stderr, "987654321") {
		t.Errorf("output quotes the tampered value: %q %q", stdout, stderr)
	}
	golden(t, "verify-tampered", stdout)
}

func TestVerifyShowValues(t *testing.T) {
	code, stdout, stderr := runVerify(t, "--strategy", mainStrategy, "--fixture", tamperedFixture(t), "--show-values")
	if code != 1 || stderr != "" || !strings.Contains(stdout, "want 0.987654321 got ") {
		t.Errorf("exit %d, stdout %q; want the values of the failing case", code, stdout)
	}
}

func TestVerifyGoldenPass(t *testing.T) {
	code, stdout, stderr := runVerify(t, "--strategy", mainStrategy, "--fixture", mainFixture, "--invalid-fixture", invalidFix)
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q; want 0", code, stderr)
	}
	golden(t, "verify-pass", stdout)
}

func TestVerifyInvalidStrategy(t *testing.T) {
	bad := strings.Replace(read(t, mainStrategy), `"schema_version": 1`, `"schema_version": 2`, 1)
	path := writeTemp(t, "strategy.json", bad)
	sum := sha256.Sum256([]byte(bad))
	fixture := strings.Replace(read(t, invalidFix), shaOf(t, mainStrategy), hex.EncodeToString(sum[:]), 1)
	code, _, stderr := runVerify(t, "--strategy", path, "--invalid-fixture", writeTemp(t, "invalid.json", fixture))
	if code != 1 || !strings.Contains(stderr, "invalid_strategy: schema_version") {
		t.Errorf("exit %d, stderr %q; want 1 and the reason", code, stderr)
	}
}

func shaOf(t *testing.T, path string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(read(t, path)))
	return hex.EncodeToString(sum[:])
}

func TestVerifyHelp(t *testing.T) {
	t.Setenv("STRATEGY_PATH", "/secret/place/strategy.json")
	code, stdout, stderr := runVerify(t, "--help")
	if code != 0 || strings.Contains(stdout+stderr, "/secret/place") {
		t.Errorf("exit %d, output %q; want 0 and no $STRATEGY_PATH value", code, stdout+stderr)
	}
}

func TestVerifyReportsEveryHashMismatch(t *testing.T) {
	code, _, stderr := runVerify(t, "--strategy", flatStrategy, "--fixture", mainFixture, "--invalid-fixture", invalidFix)
	if code != 2 || strings.Count(stderr, "does not match") != 2 {
		t.Errorf("exit %d, stderr %q; want 2 and both fixtures named", code, stderr)
	}
}

func TestDescribe(t *testing.T) {
	ms := []parity.Mismatch{
		{Field: "expected_prediction", Numeric: true, Diff: 0.0123, Want: "0.5", Got: "0.5123"},
		{Field: "expected_features[0]", Numeric: true, Diff: math.NaN(), Want: "0.1", Got: "NaN"},
		{Field: "expected_error", Diff: math.NaN(), Want: "none", Got: "gap"},
		{Field: "expected_direction", Diff: math.NaN(), Want: "1", Got: "-1"},
	}
	want := " expected_prediction diff ~1e-1; expected_features[0] diff NaN; expected_error want none got gap; expected_direction"
	if got := describe(ms, false); got != want {
		t.Errorf("describe =\n%q\nwant\n%q", got, want)
	}
	if got := describe(ms, true); !strings.Contains(got, "expected_direction want 1 got -1") || !strings.Contains(got, "want 0.5 got 0.5123") {
		t.Errorf("describe with values = %q", got)
	}
}
