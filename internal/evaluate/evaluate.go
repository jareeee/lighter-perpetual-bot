package evaluate

import (
	"errors"
	"math"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/features"
	"github.com/jareeee/lighter-perpetual-bot/internal/model"
	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// Evaluation is the result at one boundary.
type Evaluation struct {
	Features   []float64
	Prediction float64
	Direction  int // +1 long, -1 short, 0 flat
}

// Evaluate computes the features, prediction and direction of a validated
// strategy at boundary, from candles listed oldest first. Input problems
// are *InputError, checked in contract order.
func Evaluate(s strategy.Strategy, boundary time.Time, candles []Candle) (Evaluation, error) {
	if err := checkInputs(s, boundary, candles); err != nil {
		return Evaluation{}, err
	}
	closes := make([]float64, len(candles))
	for i, c := range candles {
		closes[i] = c.Close
	}
	returns := features.Returns(closes)
	x := make([]float64, len(s.Features))
	for j, f := range s.Features {
		fn, ok := features.Lookup(f.Type)
		if !ok {
			return Evaluation{}, errors.New("evaluate: strategy was not validated: unknown feature type")
		}
		v, err := fn(returns, f.Lag)
		if errors.Is(err, features.ErrLagOutOfRange) && f.Lag >= 1 {
			// Unreachable for a valid strategy; the Python reference
			// reports it the same way.
			return Evaluation{}, fail(CodeInsufficientHistory, "feature %d needs more candles", j)
		}
		if err != nil {
			return Evaluation{}, errors.New("evaluate: strategy was not validated: " + err.Error())
		}
		x[j] = v
	}
	p, err := model.Predict(s.Model.Weights, x, s.Model.Bias)
	if err != nil {
		return Evaluation{}, errors.New("evaluate: strategy was not validated: " + err.Error())
	}
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return Evaluation{}, fail(CodeNonFinitePrediction, "prediction is not finite")
	}
	return Evaluation{Features: x, Prediction: p, Direction: model.Sign(p)}, nil
}
