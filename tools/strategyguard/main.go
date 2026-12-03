// Command strategyguard refuses commits that would publish a real strategy
// file or a fixture generated from one.
//
// gitleaks cannot do this: strategy weights and lags are plain numbers, not
// secret-shaped strings. The guard instead allows only the dummy example
// strategies in examples/ (each marked with a "dummy-" name and
// "dummy.pth" source model) and fails on:
//
//   - any JSON file whose top-level "strategy_sha256" is not the hash of a
//     dummy example, which catches a real fixture under any file name;
//   - any JSON file shaped like a strategy file (top-level "features" and
//     "model") that is not byte-identical to a dummy example;
//   - any example in examples/ that is not marked as a dummy.
//
// Usage, from inside the repository:
//
//	strategyguard [file ...]   check the given files (pre-commit)
//	strategyguard -all         check every git-tracked file (CI)
//
// Exit code 0 means clean, 1 means a rule was broken, 2 means the guard
// itself failed.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("strategyguard", flag.ContinueOnError)
	flags.SetOutput(stderr)
	all := flags.Bool("all", false, "check every git-tracked file instead of the given files")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	fail := func(err error) int {
		fmt.Fprintf(stderr, "strategyguard: %v\n", err)
		return 2
	}

	root, err := git("", "rev-parse", "--show-toplevel")
	if err != nil {
		return fail(err)
	}
	root = strings.TrimSpace(root)

	tracked, err := trackedFiles(root)
	if err != nil {
		return fail(err)
	}
	var examples []string
	for _, p := range tracked {
		if isExample(p) {
			examples = append(examples, p)
		}
	}
	allow, findings, err := buildAllowlist(root, examples)
	if err != nil {
		return fail(err)
	}

	files := flags.Args()
	if *all {
		files = tracked
	} else if files, err = relativeTo(root, files); err != nil {
		return fail(err)
	}
	for _, p := range files {
		found, err := checkFile(root, p, allow)
		if err != nil {
			return fail(err)
		}
		findings = append(findings, found...)
	}

	for _, f := range findings {
		fmt.Fprintf(stderr, "strategyguard: %s: %s\n", f.path, f.rule)
	}
	if len(findings) > 0 {
		return 1
	}
	return 0
}

// trackedFiles lists the files in the git index (tracked and staged),
// slash-separated and relative to root.
func trackedFiles(root string) ([]string, error) {
	out, err := git(root, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			files = append(files, p)
		}
	}
	return files, nil
}

// relativeTo turns paths given on the command line (relative to the working
// directory) into slash-separated paths relative to root.
func relativeTo(root string, paths []string) ([]string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	// Resolve symlinks on both sides (macOS: /var -> /private/var), or
	// filepath.Rel produces a path that climbs out of root.
	if wd, err = filepath.EvalSymlinks(wd); err != nil {
		return nil, err
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	rel := make([]string, 0, len(paths))
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(wd, p)
		}
		r, err := filepath.Rel(root, p)
		if err != nil {
			return nil, err
		}
		rel = append(rel, filepath.ToSlash(r))
	}
	return rel, nil
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
