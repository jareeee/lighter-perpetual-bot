package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// A finding is a file that breaks a guard rule. Rules never quote file
// contents, so a finding can be printed in public CI logs.
type finding struct {
	path string
	rule string
}

const (
	ruleExampleNotDummy = `example strategy must have a "name" starting with "dummy-" and metadata.source_model_file "dummy.pth"`
	ruleUnknownHash     = "strategy_sha256 is not the hash of a dummy example strategy in examples/"
	ruleStrategyShaped  = "looks like a strategy file but is not a dummy example strategy in examples/"
	ruleInvalidJSON     = "is not valid JSON, so it cannot be checked for strategy content"
)

// isExample reports whether a slash-separated, repo-relative path is a dummy
// example strategy: examples/<name>.example.json, not nested deeper.
func isExample(p string) bool {
	return path.Dir(p) == "examples" && strings.HasSuffix(p, ".example.json")
}

// buildAllowlist returns the SHA-256 (lowercase hex) of every example strategy
// that is marked as a dummy. Unmarked examples are reported as findings and
// left out of the allowlist.
func buildAllowlist(root string, examples []string) (map[string]bool, []finding, error) {
	allow := make(map[string]bool)
	var findings []finding
	for _, p := range examples {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			return nil, nil, err
		}
		if !isMarkedDummy(data) {
			findings = append(findings, finding{p, ruleExampleNotDummy})
			continue
		}
		allow[digest(data)] = true
	}
	return allow, findings, nil
}

func isMarkedDummy(data []byte) bool {
	var doc struct {
		Name     string `json:"name"`
		Metadata struct {
			SourceModelFile string `json:"source_model_file"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return false
	}
	return strings.HasPrefix(doc.Name, "dummy-") && doc.Metadata.SourceModelFile == "dummy.pth"
}

// checkFile applies the guard rules to one file. Non-JSON files and files
// that no longer exist (deleted in this commit) pass.
func checkFile(root, p string, allow map[string]bool) ([]finding, error) {
	if !strings.EqualFold(path.Ext(p), ".json") {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return []finding{{p, ruleInvalidJSON}}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		// Valid JSON whose top level is not an object: nothing to check.
		return nil, nil
	}

	var findings []finding
	if raw, ok := obj["strategy_sha256"]; ok {
		var hash string
		if err := json.Unmarshal(raw, &hash); err != nil || !allow[hash] {
			findings = append(findings, finding{p, ruleUnknownHash})
		}
	}
	_, hasFeatures := obj["features"]
	_, hasModel := obj["model"]
	if hasFeatures && hasModel && !allow[digest(data)] {
		findings = append(findings, finding{p, ruleStrategyShaped})
	}
	return findings, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
