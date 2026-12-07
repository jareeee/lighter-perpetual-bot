package model

// Sign is the direction of a prediction: +1 long, -1 short, 0 flat. -0.0
// is flat. The evaluator rejects a non-finite prediction before this; NaN
// would give 0.
func Sign(prediction float64) int {
	switch {
	case prediction > 0:
		return 1
	case prediction < 0:
		return -1
	default:
		return 0
	}
}
