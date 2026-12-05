package strictjson

import (
	"math"
	"regexp"
	"strconv"
	"time"
)

// Decoder converts nodes to Go values. It keeps the first error; once it has
// one, every method returns a zero value, so a caller reads straight through
// and checks Err once at the end.
type Decoder struct {
	err error
}

// Err returns the first error, an *Error, or nil.
func (d *Decoder) Err() error { return d.err }

// Fail records an error at path unless one is already recorded. The reason
// must not contain a value from the document.
func (d *Decoder) Fail(path, reason string) {
	if d.err == nil {
		d.err = errorf("%s: %s", where(path), reason)
	}
}

func (d *Decoder) expect(n *Node, path string, kind nodeKind, what string) bool {
	if d.err != nil {
		return false
	}
	if n.kind != kind {
		d.Fail(path, "must be "+what)
		return false
	}
	return true
}

// Object checks that n is an object with exactly the given fields, and
// returns its fields.
func (d *Decoder) Object(n *Node, path string, fields ...string) map[string]*Node {
	if !d.expect(n, path, kindObject, "an object") {
		return nil
	}
	want := make(map[string]bool, len(fields))
	for _, f := range fields {
		want[f] = true
	}
	for _, k := range n.keys {
		if !want[k] {
			d.err = errorf("%s: unknown field %q", where(path), k)
			return nil
		}
	}
	for _, f := range fields {
		if _, ok := n.fields[f]; !ok {
			d.err = errorf("%s: missing field %q", where(path), f)
			return nil
		}
	}
	return n.fields
}

// Array checks that n is an array and returns its items.
func (d *Decoder) Array(n *Node, path string) []*Node {
	if !d.expect(n, path, kindArray, "an array") {
		return nil
	}
	return n.items
}

// Str checks that n is a string and returns it.
func (d *Decoder) Str(n *Node, path string) string {
	if !d.expect(n, path, kindString, "a string") {
		return ""
	}
	return n.text
}

var integerLiteral = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// Integer accepts only JSON integer literals: 16, not 16.0, 1.6e1, "16" or true.
func (d *Decoder) Integer(n *Node, path string) int {
	if !d.expect(n, path, kindNumber, "an integer") {
		return 0
	}
	v, err := strconv.Atoi(n.text)
	if !integerLiteral.MatchString(n.text) || err != nil {
		d.Fail(path, "must be an integer")
		return 0
	}
	return v
}

// Number accepts any JSON number that is finite as a float64. 1e400
// overflows, so it is rejected like NaN and Infinity (not JSON at all).
func (d *Decoder) Number(n *Node, path string) float64 {
	if !d.expect(n, path, kindNumber, "a number") {
		return 0
	}
	v, err := strconv.ParseFloat(n.text, 64)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
		d.Fail(path, "must be a finite number")
		return 0
	}
	return v
}

var utcPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)

// ParseUTC parses a YYYY-MM-DDTHH:MM:SSZ time and reports whether it is a
// real time. The pattern comes first because time.Parse alone accepts
// fractional seconds. Year 0 is rejected to match the Python reference,
// whose datetime starts at year 1.
func ParseUTC(v string) (time.Time, bool) {
	if !utcPattern.MatchString(v) {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02T15:04:05Z", v)
	if err != nil || t.Year() < 1 {
		return time.Time{}, false
	}
	return t, true
}
