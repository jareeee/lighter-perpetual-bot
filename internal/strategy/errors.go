package strategy

import (
	"errors"
	"fmt"

	"github.com/jareeee/lighter-perpetual-bot/internal/strictjson"
)

// CodeInvalidStrategy is the contract's error code for any rejected strategy
// file.
const CodeInvalidStrategy = "invalid_strategy"

// InvalidError reports why a strategy file was rejected. Reason names the
// broken rule and the field path, never a field value: the strategy is
// secret and error messages end up in logs.
type InvalidError struct {
	Reason string
}

func (e *InvalidError) Error() string { return CodeInvalidStrategy + ": " + e.Reason }

// Code returns the contract error code, always CodeInvalidStrategy.
func (e *InvalidError) Code() string { return CodeInvalidStrategy }

func invalid(format string, args ...any) *InvalidError {
	return &InvalidError{Reason: fmt.Sprintf(format, args...)}
}

// asInvalid turns a strictjson rejection into an *InvalidError with the same
// reason.
func asInvalid(err error) *InvalidError {
	var e *strictjson.Error
	if errors.As(err, &e) {
		return &InvalidError{Reason: e.Reason}
	}
	return invalid("malformed document")
}
