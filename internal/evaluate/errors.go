package evaluate

// Input error codes, in the order the checks run (CONTRACT.md, "Evaluating
// a boundary"). The first violation is reported and evaluation stops.
const (
	CodeMisalignedBoundary  = "misaligned_boundary"
	CodeInsufficientHistory = "insufficient_history"
	CodeUnsorted            = "unsorted"
	CodeGap                 = "gap"
	CodeMisalignedEnd       = "misaligned_end"
	CodeInvalidClose        = "invalid_close"
	CodeNonFinitePrediction = "non_finite_prediction"
)

// InputError reports why a boundary cannot be evaluated. Code is one of the
// Code constants; Reason says where, by candle index, never by value.
type InputError struct {
	Code   string
	Reason string
}

func (e *InputError) Error() string { return e.Code + ": " + e.Reason }
