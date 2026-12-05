package strictjson

import (
	"testing"
	"time"
)

func TestParseUTC(t *testing.T) {
	got, ok := ParseUTC("2026-10-30T04:00:00Z")
	if want := time.Date(2026, 10, 30, 4, 0, 0, 0, time.UTC); !ok || !got.Equal(want) || got.Location() != time.UTC {
		t.Errorf("ParseUTC = %v, %v, want %v in UTC", got, ok, want)
	}
	// The full rule set is tested through strategy's trained_at cases.
	for _, v := range []string{"0000-01-01T00:00:00Z", "2026-01-01T00:00:00.5Z", "2026-02-29T00:00:00Z"} {
		if _, ok := ParseUTC(v); ok {
			t.Errorf("ParseUTC(%q) accepted, want rejected", v)
		}
	}
}

func TestDecoderKeepsFirstError(t *testing.T) {
	root, err := Parse([]byte(`{"a": "x", "b": 1.5}`))
	if err != nil {
		t.Fatal(err)
	}
	d := &Decoder{}
	f := d.Object(root, "", "a", "b")
	d.Integer(f["a"], "a")
	d.Integer(f["b"], "b")
	if err := d.Err(); err == nil || err.Error() != "a: must be an integer" {
		t.Errorf("Err() = %v, want the first error only", err)
	}
}
