// Package parity loads parity fixtures and checks the bot against them
// (CONTRACT.md, "Parity fixture" and "Invalid strategy fixture").
package parity

import (
	"fmt"
	"regexp"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/evaluate"
	"github.com/jareeee/lighter-perpetual-bot/internal/strictjson"
)

// Candle is one candle of a fixture case, in the order the case lists it.
type Candle = evaluate.Candle

// Case is a boundary the evaluator must accept, with its expected results.
type Case struct {
	Name               string
	Boundary           time.Time
	Candles            []Candle
	ExpectedFeatures   []float64
	ExpectedPrediction float64
	ExpectedDirection  int
}

// ErrorCase is a boundary the evaluator must reject with ExpectedError.
type ErrorCase struct {
	Name          string
	Boundary      time.Time
	Candles       []Candle
	ExpectedError string
}

// Fixture is a parity fixture. StrategySHA256 names the strategy file the
// cases were generated from; checking it is the caller's job.
type Fixture struct {
	StrategySHA256 string
	Cases          []Case
	ErrorCases     []ErrorCase
}

// ParseFixture decodes a parity fixture strictly. Errors name a field path,
// never a value: fixtures of the real strategy are secret.
func ParseFixture(data []byte) (Fixture, error) {
	root, err := strictjson.Parse(data)
	if err != nil {
		return Fixture{}, fmt.Errorf("parity fixture: %w", err)
	}
	d := &strictjson.Decoder{}
	f := d.Object(root, "", "schema_version", "strategy_sha256", "cases", "error_cases")
	fx := Fixture{StrategySHA256: header(d, f)}
	seen := names{}
	for i, n := range d.Array(f["cases"], "cases") {
		p := strictjson.Index("cases", i)
		c := d.Object(n, p, "name", "boundary", "candles", "expected_features", "expected_prediction", "expected_direction")
		k := Case{
			Name:               seen.add(d, c["name"], p),
			Boundary:           utc(d, c["boundary"], strictjson.Join(p, "boundary")),
			Candles:            candles(d, c["candles"], strictjson.Join(p, "candles")),
			ExpectedPrediction: d.Number(c["expected_prediction"], strictjson.Join(p, "expected_prediction")),
			ExpectedDirection:  d.Integer(c["expected_direction"], strictjson.Join(p, "expected_direction")),
		}
		for j, x := range d.Array(c["expected_features"], strictjson.Join(p, "expected_features")) {
			k.ExpectedFeatures = append(k.ExpectedFeatures, d.Number(x, strictjson.Index(strictjson.Join(p, "expected_features"), j)))
		}
		if k.ExpectedDirection < -1 || k.ExpectedDirection > 1 {
			d.Fail(strictjson.Join(p, "expected_direction"), "must be -1, 0 or 1")
		}
		fx.Cases = append(fx.Cases, k)
	}
	for i, n := range d.Array(f["error_cases"], "error_cases") {
		p := strictjson.Index("error_cases", i)
		c := d.Object(n, p, "name", "boundary", "candles", "expected_error")
		fx.ErrorCases = append(fx.ErrorCases, ErrorCase{
			Name:          seen.add(d, c["name"], p),
			Boundary:      utc(d, c["boundary"], strictjson.Join(p, "boundary")),
			Candles:       candles(d, c["candles"], strictjson.Join(p, "candles")),
			ExpectedError: nonEmpty(d, c["expected_error"], strictjson.Join(p, "expected_error")),
		})
	}
	if len(fx.Cases)+len(fx.ErrorCases) == 0 {
		d.Fail("", "must have at least one case") // so verify cannot pass on an empty file
	}
	if err := d.Err(); err != nil {
		return Fixture{}, fmt.Errorf("parity fixture: %w", err)
	}
	return fx, nil
}

// header checks the fields both formats share and returns strategy_sha256.
func header(d *strictjson.Decoder, f map[string]*strictjson.Node) string {
	if d.Integer(f["schema_version"], "schema_version") != 1 {
		d.Fail("schema_version", "must be 1")
	}
	sha := d.Str(f["strategy_sha256"], "strategy_sha256")
	if !sha256Hex.MatchString(sha) {
		d.Fail("strategy_sha256", "must be 64 lowercase hex characters")
	}
	return sha
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func candles(d *strictjson.Decoder, n *strictjson.Node, path string) []Candle {
	var out []Candle
	for i, cn := range d.Array(n, path) {
		p := strictjson.Index(path, i)
		c := d.Object(cn, p, "open_time", "close")
		out = append(out, Candle{
			OpenTime: utc(d, c["open_time"], strictjson.Join(p, "open_time")),
			Close:    d.Number(c["close"], strictjson.Join(p, "close")),
		})
	}
	return out
}

func utc(d *strictjson.Decoder, n *strictjson.Node, path string) time.Time {
	s := d.Str(n, path)
	if d.Err() != nil {
		return time.Time{}
	}
	t, ok := strictjson.ParseUTC(s)
	if !ok {
		d.Fail(path, "must be a valid UTC time formatted YYYY-MM-DDTHH:MM:SSZ")
	}
	return t
}

func nonEmpty(d *strictjson.Decoder, n *strictjson.Node, path string) string {
	s := d.Str(n, path)
	if d.Err() == nil && s == "" {
		d.Fail(path, "must be a non-empty string")
	}
	return s
}

// names checks that case names are non-empty and unique across a fixture,
// since verify reports each case by name.
type names map[string]bool

func (seen names) add(d *strictjson.Decoder, n *strictjson.Node, path string) string {
	path = strictjson.Join(path, "name")
	s := nonEmpty(d, n, path)
	if d.Err() == nil && seen[s] {
		d.Fail(path, "repeats the name of an earlier case")
	}
	seen[s] = true
	return s
}
