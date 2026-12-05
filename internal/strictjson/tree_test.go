package strictjson

import (
	"errors"
	"strings"
	"testing"
)

func TestParseTreeKeepsStructure(t *testing.T) {
	root, err := Parse([]byte(`{"b": [16, 16.0, -1.25e-1], "a": {"s": "x", "t": true, "n": null}}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := strings.Join(root.keys, ","); got != "b,a" {
		t.Errorf("keys = %q, want document order %q", got, "b,a")
	}
	// Number literals are kept as written, so 16 and 16.0 stay distinct.
	var literals []string
	for _, item := range root.fields["b"].items {
		literals = append(literals, item.text)
	}
	if got := strings.Join(literals, " "); got != "16 16.0 -1.25e-1" {
		t.Errorf("number literals = %q", got)
	}
	a := root.fields["a"].fields
	if a["s"].kind != kindString || a["s"].text != "x" || a["t"].kind != kindBool || a["n"].kind != kindNull {
		t.Errorf("nested object decoded wrongly: %+v", a)
	}
}

func TestParseTreeRejects(t *testing.T) {
	tests := []struct{ name, doc, reason string }{
		{"duplicate top-level key", `{"a": 1, "a": 2}`, `top level: duplicate key "a"`},
		{"duplicate nested key", `{"x": [{"a": 1, "a": 1}]}`, `x[0]: duplicate key "a"`},
		{"trailing value", `{} {}`, "unexpected data after the top-level value"},
		{"trailing garbage", `{} x`, "unexpected data after the top-level value"},
		{"invalid UTF-8", "{\"a\": \"\xff\"}", "document is not valid UTF-8"},
		{"empty", ``, "top level: malformed JSON"},
		{"truncated", `{"a": [1, 2`, "malformed JSON"},
		{"NaN literal", `{"w": [NaN]}`, "w[0]: malformed JSON"},
		{"Infinity literal", `{"w": Infinity}`, "w: malformed JSON"},
		{"single quotes", `{'a': 1}`, "malformed JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.doc))
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("error = %v, want *Error", err)
			}
			if !strings.Contains(e.Reason, tt.reason) {
				t.Errorf("reason = %q, want it to contain %q", e.Reason, tt.reason)
			}
		})
	}
}

func TestParseTreeErrorOmitsDocumentBytes(t *testing.T) {
	// encoding/json's own message would be "invalid character '9' ...".
	_, err := Parse([]byte(`{"w": [0.5, 9x]}`))
	if err == nil || strings.Contains(err.Error(), "9") {
		t.Errorf("error = %v, want a rejection that does not quote the document", err)
	}
}

func FuzzParseTree(f *testing.F) {
	f.Add([]byte(`{"a": [1, {"b": null}], "c": "d"}`))
	f.Add([]byte(`{"a": 1, "a": 2}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := Parse(data)
		var e *Error
		if err != nil && !errors.As(err, &e) {
			t.Fatalf("error %v is not an *Error", err)
		}
	})
}
