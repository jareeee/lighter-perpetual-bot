package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

// Node is one parsed JSON value. Numbers keep their literal text, so the
// decoder can tell the integer 16 from the float 16.0.
type Node struct {
	kind   nodeKind
	text   string // string value, or number literal
	keys   []string
	fields map[string]*Node
	items  []*Node
}

type nodeKind int

const (
	kindObject nodeKind = iota
	kindArray
	kindString
	kindNumber
	kindBool
	kindNull
)

// Parse parses one JSON document strictly. It rejects invalid UTF-8,
// duplicate object keys at any depth and any data after the top-level
// value. encoding/json alone accepts all three.
func Parse(data []byte) (*Node, error) {
	if !utf8.Valid(data) {
		return nil, errorf("document is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	root, err := readNode(dec, "")
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errorf("unexpected data after the top-level value")
	}
	return root, nil
}

func readNode(dec *json.Decoder, path string) (*Node, error) {
	tok, err := dec.Token()
	if err != nil {
		// The decoder's message can quote document bytes; keep it out.
		return nil, errorf("%s: malformed JSON", where(path))
	}
	switch t := tok.(type) {
	case json.Delim:
		if t == '{' {
			return readObject(dec, path)
		}
		return readArray(dec, path)
	case string:
		return &Node{kind: kindString, text: t}, nil
	case json.Number:
		return &Node{kind: kindNumber, text: string(t)}, nil
	case bool:
		return &Node{kind: kindBool}, nil
	default: // nil
		return &Node{kind: kindNull}, nil
	}
}

func readObject(dec *json.Decoder, path string) (*Node, error) {
	n := &Node{kind: kindObject, fields: map[string]*Node{}}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, errorf("%s: malformed JSON", where(path))
		}
		key := tok.(string) // the decoder guarantees object keys are strings
		if _, dup := n.fields[key]; dup {
			return nil, errorf("%s: duplicate key %q", where(path), key)
		}
		child, err := readNode(dec, Join(path, key))
		if err != nil {
			return nil, err
		}
		n.keys = append(n.keys, key)
		n.fields[key] = child
	}
	if _, err := dec.Token(); err != nil { // closing '}'
		return nil, errorf("%s: malformed JSON", where(path))
	}
	return n, nil
}

func readArray(dec *json.Decoder, path string) (*Node, error) {
	n := &Node{kind: kindArray}
	for dec.More() {
		child, err := readNode(dec, Index(path, len(n.items)))
		if err != nil {
			return nil, err
		}
		n.items = append(n.items, child)
	}
	if _, err := dec.Token(); err != nil { // closing ']'
		return nil, errorf("%s: malformed JSON", where(path))
	}
	return n, nil
}

// where, Join and Index build the field paths used in error reasons, such
// as "features[1].lag".
func where(path string) string {
	if path == "" {
		return "top level"
	}
	return path
}

func Join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func Index(path string, i int) string {
	return path + "[" + strconv.Itoa(i) + "]"
}
