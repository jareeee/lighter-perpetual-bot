package strategy

import (
	"math"
	"regexp"
	"strconv"
)

// Parse decodes a strategy file strictly. Every object must have exactly the
// contract's fields, integer fields must be JSON integer literals, and
// floats must be finite. The value rules (see validate) are applied after
// decoding. Any violation is an *InvalidError.
func Parse(data []byte) (Strategy, error) {
	root, err := parseTree(data)
	if err != nil {
		return Strategy{}, err
	}
	d := &decoder{}
	f := d.object(root, "", "schema_version", "name", "symbol", "interval",
		"candle_start_hour_utc", "decision_hours_utc", "min_history_candles",
		"features", "model", "signal", "metadata")
	s := Strategy{
		SchemaVersion:      d.integer(f["schema_version"], "schema_version"),
		Name:               d.str(f["name"], "name"),
		Symbol:             d.str(f["symbol"], "symbol"),
		Interval:           d.str(f["interval"], "interval"),
		CandleStartHourUTC: d.integer(f["candle_start_hour_utc"], "candle_start_hour_utc"),
		MinHistoryCandles:  d.integer(f["min_history_candles"], "min_history_candles"),
	}
	for i, h := range d.array(f["decision_hours_utc"], "decision_hours_utc") {
		s.DecisionHoursUTC = append(s.DecisionHoursUTC, d.integer(h, index("decision_hours_utc", i)))
	}
	for i, fn := range d.array(f["features"], "features") {
		p := index("features", i)
		ff := d.object(fn, p, "type", "lag")
		s.Features = append(s.Features, Feature{
			Type: d.str(ff["type"], join(p, "type")),
			Lag:  d.integer(ff["lag"], join(p, "lag")),
		})
	}
	m := d.object(f["model"], "model", "type", "weights", "bias")
	s.Model.Type = d.str(m["type"], "model.type")
	for i, w := range d.array(m["weights"], "model.weights") {
		s.Model.Weights = append(s.Model.Weights, d.number(w, index("model.weights", i)))
	}
	s.Model.Bias = d.number(m["bias"], "model.bias")
	sig := d.object(f["signal"], "signal", "type")
	s.Signal.Type = d.str(sig["type"], "signal.type")
	md := d.object(f["metadata"], "metadata", "trained_at", "source_model_file", "source_model_sha256")
	s.Metadata = Metadata{
		TrainedAt:         d.str(md["trained_at"], "metadata.trained_at"),
		SourceModelFile:   d.str(md["source_model_file"], "metadata.source_model_file"),
		SourceModelSHA256: d.str(md["source_model_sha256"], "metadata.source_model_sha256"),
	}
	if d.err != nil {
		return Strategy{}, d.err
	}
	if err := validate(&s); err != nil {
		return Strategy{}, err
	}
	return s, nil
}

// decoder converts nodes to Go values. It keeps the first error; once it has
// one, every method returns a zero value, so Parse reads straight through.
type decoder struct {
	err error
}

func (d *decoder) fail(format string, args ...any) {
	if d.err == nil {
		d.err = invalid(format, args...)
	}
}

func (d *decoder) expect(n *node, path string, kind nodeKind, what string) bool {
	if d.err != nil {
		return false
	}
	if n.kind != kind {
		d.fail("%s: must be %s", where(path), what)
		return false
	}
	return true
}

// object checks that n is an object with exactly the given fields, and
// returns its fields.
func (d *decoder) object(n *node, path string, fields ...string) map[string]*node {
	if !d.expect(n, path, kindObject, "an object") {
		return nil
	}
	want := make(map[string]bool, len(fields))
	for _, f := range fields {
		want[f] = true
	}
	for _, k := range n.keys {
		if !want[k] {
			d.fail("%s: unknown field %q", where(path), k)
			return nil
		}
	}
	for _, f := range fields {
		if _, ok := n.fields[f]; !ok {
			d.fail("%s: missing field %q", where(path), f)
			return nil
		}
	}
	return n.fields
}

func (d *decoder) array(n *node, path string) []*node {
	if !d.expect(n, path, kindArray, "an array") {
		return nil
	}
	return n.items
}

func (d *decoder) str(n *node, path string) string {
	if !d.expect(n, path, kindString, "a string") {
		return ""
	}
	return n.text
}

var integerLiteral = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// integer accepts only JSON integer literals: 16, not 16.0, 1.6e1, "16" or true.
func (d *decoder) integer(n *node, path string) int {
	if !d.expect(n, path, kindNumber, "an integer") {
		return 0
	}
	v, err := strconv.Atoi(n.text)
	if !integerLiteral.MatchString(n.text) || err != nil {
		d.fail("%s: must be an integer", where(path))
		return 0
	}
	return v
}

// number accepts any JSON number that is finite as a float64. 1e400
// overflows, so it is rejected like NaN and Infinity (not JSON at all).
func (d *decoder) number(n *node, path string) float64 {
	if !d.expect(n, path, kindNumber, "a number") {
		return 0
	}
	v, err := strconv.ParseFloat(n.text, 64)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
		d.fail("%s: must be a finite number", where(path))
		return 0
	}
	return v
}
