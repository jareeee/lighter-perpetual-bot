package features

// Func computes one feature value from the returns of the candle closes
// (see Returns), which the evaluator computes once per boundary.
type Func func(returns []float64, lag int) (float64, error)

// registry maps a feature "type" from the strategy file to its
// implementation. A new feature type is a new entry here, not a switch in
// the evaluator; the strategy validator accepts exactly these types.
var registry = map[string]Func{
	"close_log_return": closeLogReturn,
}

// Lookup returns the implementation of a feature type.
func Lookup(featureType string) (Func, bool) {
	f, ok := registry[featureType]
	return f, ok
}
