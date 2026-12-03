package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const dummyStrategy = `{"name": "dummy-test", "features": [], "model": {}, "metadata": {"source_model_file": "dummy.pth"}}`

// newRepo creates a git repository with the given files, all staged, and
// makes it the working directory for the test.
func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	t.Chdir(root)
	return root
}

func fixtureFor(strategy string) string {
	return `{"schema_version": 1, "strategy_sha256": "` + digest([]byte(strategy)) + `", "cases": []}`
}

func TestRun(t *testing.T) {
	otherStrategy := strings.Replace(dummyStrategy, "dummy-test", "dummy-other", 1)
	realStrategy := `{"name": "eth-12h-linear", "features": [], "model": {}, "metadata": {"source_model_file": "model.pth"}}`

	tests := []struct {
		name      string
		files     map[string]string
		args      []string
		wantCode  int
		wantRules []string
	}{
		{
			name: "clean repo",
			files: map[string]string{
				"examples/strategy.example.json":           dummyStrategy,
				"internal/parity/testdata/parity.json":     fixtureFor(dummyStrategy),
				"internal/parity/testdata/not-object.json": `[1, 2, 3]`,
				"README.md": "# readme",
			},
			args:     []string{"-all"},
			wantCode: 0,
		},
		{
			name: "fixture with unknown hash under an innocent name",
			files: map[string]string{
				"examples/strategy.example.json": dummyStrategy,
				"notes/foo.json":                 fixtureFor(realStrategy),
			},
			args:      []string{"-all"},
			wantCode:  1,
			wantRules: []string{"notes/foo.json: " + ruleUnknownHash},
		},
		{
			name: "strategy-shaped file not in examples",
			files: map[string]string{
				"examples/strategy.example.json": dummyStrategy,
				"config/bot.json":                otherStrategy,
			},
			args:      []string{"-all"},
			wantCode:  1,
			wantRules: []string{"config/bot.json: " + ruleStrategyShaped},
		},
		{
			name: "copy of a dummy example elsewhere is allowed",
			files: map[string]string{
				"examples/strategy.example.json": dummyStrategy,
				"testdata/copy.json":             dummyStrategy,
			},
			args:     []string{"-all"},
			wantCode: 0,
		},
		{
			name: "real strategy copied into examples",
			files: map[string]string{
				"examples/strategy.example.json": realStrategy,
				"testdata/parity.json":           fixtureFor(realStrategy),
			},
			args:     []string{"-all"},
			wantCode: 1,
			wantRules: []string{
				"examples/strategy.example.json: " + ruleExampleNotDummy,
				"examples/strategy.example.json: " + ruleStrategyShaped,
				"testdata/parity.json: " + ruleUnknownHash,
			},
		},
		{
			name: "invalid JSON fails closed",
			files: map[string]string{
				"testdata/broken.json": `{"strategy_sha256": NaN`,
			},
			args:      []string{"-all"},
			wantCode:  1,
			wantRules: []string{"testdata/broken.json: " + ruleInvalidJSON},
		},
		{
			name: "only the given files are checked",
			files: map[string]string{
				"examples/strategy.example.json": dummyStrategy,
				"a.json":                         fixtureFor(realStrategy),
				"b.json":                         fixtureFor(dummyStrategy),
			},
			args:     []string{"b.json"},
			wantCode: 0,
		},
		{
			name: "deleted file passes",
			files: map[string]string{
				"examples/strategy.example.json": dummyStrategy,
			},
			args:     []string{"gone.json"},
			wantCode: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newRepo(t, tt.files)
			var stderr bytes.Buffer
			code := run(tt.args, &stderr)
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d; stderr:\n%s", code, tt.wantCode, stderr.String())
			}
			for _, rule := range tt.wantRules {
				if !strings.Contains(stderr.String(), rule) {
					t.Errorf("stderr missing %q; got:\n%s", rule, stderr.String())
				}
			}
		})
	}
}

func TestFindingsNeverQuoteContents(t *testing.T) {
	secret := `{"name": "eth-12h-linear", "features": [{"type": "close_log_return", "lag": 7}], "model": {"weights": [0.123456789]}}`
	newRepo(t, map[string]string{"leak.json": secret})
	var stderr bytes.Buffer
	if code := run([]string{"-all"}, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	for _, s := range []string{"eth-12h-linear", "0.123456789", `"lag": 7`} {
		if strings.Contains(stderr.String(), s) {
			t.Errorf("output quotes file contents %q:\n%s", s, stderr.String())
		}
	}
}

func TestIsExample(t *testing.T) {
	for p, want := range map[string]bool{
		"examples/strategy.example.json":      true,
		"examples/strategy-flat.example.json": true,
		"examples/nested/x.example.json":      false,
		"other/strategy.example.json":         false,
		"examples/strategy.json":              false,
	} {
		if got := isExample(p); got != want {
			t.Errorf("isExample(%q) = %v, want %v", p, got, want)
		}
	}
}
