package strategy

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func writeTemp(t *testing.T, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "strategy.json")
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadReturnsStrategyAndHash(t *testing.T) {
	s, sum, err := Load(writeTemp(t, validDoc))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if sum != sha256.Sum256([]byte(validDoc)) {
		t.Errorf("hash = %x, want the SHA-256 of the file bytes", sum)
	}
	if s.Name != "dummy-test" {
		t.Errorf("Name = %q, want the parsed strategy", s.Name)
	}
}

func TestLoadInvalidStillReturnsHash(t *testing.T) {
	doc := edit(t, `"schema_version": 1`, `"schema_version": 2`)
	_, sum, err := Load(writeTemp(t, doc))
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("error = %v, want *InvalidError", err)
	}
	if sum != sha256.Sum256([]byte(doc)) {
		t.Errorf("hash = %x, want the SHA-256 of the file bytes", sum)
	}
}

func TestLoadMissingFileIsNotInvalid(t *testing.T) {
	_, _, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	var inv *InvalidError
	if !errors.Is(err, fs.ErrNotExist) || errors.As(err, &inv) {
		t.Errorf("error = %v, want a not-exist error that is not *InvalidError", err)
	}
}
