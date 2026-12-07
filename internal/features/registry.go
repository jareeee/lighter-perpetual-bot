package features

// Func computes one feature value from candle closes, oldest first.
type Func func(closes []float64, lag int) float64

// registry maps a feature "type" from the strategy file to its
// implementation. A new feature type is a new entry here, not a switch in
// the evaluator.
var registry = map[string]Func{
	"close_log_return": closeLogReturn,
}

// Lookup returns the implementation of a feature type.
func Lookup(featureType string) (Func, bool) {
	f, ok := registry[featureType]
	return f, ok
}
