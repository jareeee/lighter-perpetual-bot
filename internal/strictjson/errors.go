// Package strictjson reads JSON strictly, for files whose content is secret:
// strategy files and the fixtures generated from them. It rejects what
// encoding/json lets through (duplicate keys, trailing data, integers written
// as floats), and its error reasons name a field path, never a value.
package strictjson

import "fmt"

// Error reports why a document was rejected. Reason names the broken rule
// and the field path, never a value from the document.
type Error struct {
	Reason string
}

func (e *Error) Error() string { return e.Reason }

func errorf(format string, args ...any) *Error {
	return &Error{Reason: fmt.Sprintf(format, args...)}
}
