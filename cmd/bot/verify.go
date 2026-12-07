package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jareeee/lighter-perpetual-bot/internal/parity"
	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// hashPrefix is how much of a SHA-256 verify prints: enough to tell files
// apart, not the whole hash.
const hashPrefix = 12

// fixtureRun is one fixture given on the command line.
type fixtureRun struct {
	name   string // base name, for the summary line
	sha256 string // the fixture's strategy_sha256
	run    func(strategy.Strategy) parity.Report
}

// verify checks a strategy file against parity fixtures. Exit codes: 0 all
// cases pass, 1 a case fails or the strategy is invalid, 2 usage, I/O,
// fixture format or hash mismatch.
func verify(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var strategyPath, fixturePath, invalidPath string
	fs.Func("strategy", "strategy `file` (default $STRATEGY_PATH)", once(&strategyPath))
	fs.Func("fixture", "parity fixture `file`", once(&fixturePath))
	fs.Func("invalid-fixture", "invalid strategy fixture `file`", once(&invalidPath))
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	if strategyPath == "" {
		strategyPath = os.Getenv("STRATEGY_PATH")
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "bot verify: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if strategyPath == "" {
		fmt.Fprintln(stderr, "bot verify: give --strategy or set STRATEGY_PATH")
		return 2
	}
	if fixturePath == "" && invalidPath == "" {
		fmt.Fprintln(stderr, "bot verify: give --fixture, --invalid-fixture or both")
		return 2
	}

	// An invalid strategy is reported only after the hash check: a fixture
	// for another file says more than the file's own problem.
	s, sum, loadErr := strategy.Load(strategyPath)
	var inv *strategy.InvalidError
	if loadErr != nil && !errors.As(loadErr, &inv) {
		fmt.Fprintf(stderr, "bot verify: %v\n", loadErr)
		return 2
	}
	strategySHA := hex.EncodeToString(sum[:])

	var runs []fixtureRun
	if fixturePath != "" {
		fx, err := readFixture(fixturePath, parity.ParseFixture)
		if err != nil {
			fmt.Fprintf(stderr, "bot verify: %v\n", err)
			return 2
		}
		runs = append(runs, fixtureRun{filepath.Base(fixturePath), fx.StrategySHA256,
			func(s strategy.Strategy) parity.Report { return parity.Run(s, fx) }})
	}
	if invalidPath != "" {
		fx, err := readFixture(invalidPath, parity.ParseInvalidFixture)
		if err != nil {
			fmt.Fprintf(stderr, "bot verify: %v\n", err)
			return 2
		}
		runs = append(runs, fixtureRun{filepath.Base(invalidPath), fx.StrategySHA256,
			func(strategy.Strategy) parity.Report { return parity.RunInvalid(fx) }})
	}
	mismatch := false
	for _, r := range runs {
		if r.sha256 != strategySHA {
			fmt.Fprintf(stderr, "bot verify: fixture strategy_sha256 does not match strategy file (%s: %s…, strategy: %s…)\n",
				r.name, r.sha256[:hashPrefix], strategySHA[:hashPrefix])
			mismatch = true
		}
	}
	if mismatch {
		return 2
	}
	if inv != nil { // its reason names no values
		fmt.Fprintf(stderr, "bot verify: strategy file: %v\n", inv)
		return 1
	}

	code := 0
	fmt.Fprintf(stdout, "strategy %s…", strategySHA[:hashPrefix])
	for _, r := range runs {
		report := r.run(s)
		fmt.Fprintf(stdout, "  %s %d/%d", r.name, report.Passed(), report.Total())
		if report.Passed() != report.Total() {
			code = 1
		}
	}
	fmt.Fprintln(stdout)
	return code
}

// once returns a flag setter that rejects a second value, so a repeated
// --fixture cannot silently drop the first file.
func once(dst *string) func(string) error {
	set := false
	return func(v string) error {
		if set {
			return errors.New("given more than once")
		}
		if v == "" {
			return errors.New("empty value")
		}
		set, *dst = true, v
		return nil
	}
}

func readFixture[T any](path string, parse func([]byte) (T, error)) (T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		var zero T
		return zero, err
	}
	return parse(data)
}
