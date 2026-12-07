package evaluate

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// The main example: min_history_candles 6, decision hours [4, 16].
func example(t *testing.T) strategy.Strategy {
	t.Helper()
	s, _, err := strategy.Load("../../examples/strategy.example.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var boundary = time.Date(2026, 10, 30, 4, 0, 0, 0, time.UTC)

// window returns n valid candles that end 12h before b.
func window(b time.Time, n int) []Candle {
	out := make([]Candle, n)
	for i := range out {
		out[i] = Candle{OpenTime: b.Add(-Interval * time.Duration(n-i)), Close: 2000 + float64(i)}
	}
	return out
}

func with(c []Candle, edit func([]Candle)) []Candle {
	c = append([]Candle(nil), c...)
	edit(c)
	return c
}

func TestCheckInputs(t *testing.T) {
	s := example(t)
	good := window(boundary, 8)
	swap := func(c []Candle) { c[2], c[3] = c[3], c[2] }
	drop := func(c []Candle, i int) []Candle { return append(append([]Candle(nil), c[:i]...), c[i+1:]...) }
	tests := []struct {
		name     string
		boundary time.Time
		candles  []Candle
		want     string // "" means valid
	}{
		{"valid", boundary, good, ""},
		{"exactly min history", boundary, window(boundary, 6), ""},
		{"other decision hour", boundary.Add(12 * time.Hour), window(boundary.Add(12*time.Hour), 6), ""},
		{"boundary in another time zone", boundary.In(time.FixedZone("UTC+7", 7*3600)), good, ""},
		{"boundary not a decision hour", boundary.Add(time.Hour), good, CodeMisalignedBoundary},
		{"boundary off the hour", boundary.Add(30 * time.Minute), good, CodeMisalignedBoundary},
		{"boundary off by a nanosecond", boundary.Add(time.Nanosecond), good, CodeMisalignedBoundary},
		{"misaligned boundary before short history", boundary.Add(time.Hour), good[:2], CodeMisalignedBoundary},
		{"one candle short", boundary, window(boundary, 5), CodeInsufficientHistory},
		{"no candles", boundary, nil, CodeInsufficientHistory},
		{"short history before gap", boundary, drop(window(boundary, 6), 3), CodeInsufficientHistory},
		{"unsorted", boundary, with(good, swap), CodeUnsorted},
		{"unsorted before gap", boundary, drop(with(good, swap), 6), CodeUnsorted},
		{"missing candle", boundary, drop(good, 3), CodeGap},
		{"duplicate candle", boundary, with(good, func(c []Candle) { c[3].OpenTime = c[2].OpenTime }), CodeGap},
		{"gap before misaligned end", boundary.Add(24 * time.Hour), drop(good, 3), CodeGap},
		{"ends one candle early", boundary.Add(24 * time.Hour), good, CodeMisalignedEnd},
		{"misaligned end before invalid close", boundary.Add(24 * time.Hour), with(good, func(c []Candle) { c[0].Close = 0 }), CodeMisalignedEnd},
		{"zero close", boundary, with(good, func(c []Candle) { c[0].Close = 0 }), CodeInvalidClose},
		{"negative close", boundary, with(good, func(c []Candle) { c[7].Close = -1 }), CodeInvalidClose},
		{"NaN close", boundary, with(good, func(c []Candle) { c[4].Close = math.NaN() }), CodeInvalidClose},
		{"infinite close", boundary, with(good, func(c []Candle) { c[4].Close = math.Inf(1) }), CodeInvalidClose},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkInputs(s, tt.boundary, tt.candles)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("checkInputs = %v, want nil", err)
				}
				return
			}
			var ie *InputError
			if !errors.As(err, &ie) || ie.Code != tt.want {
				t.Errorf("checkInputs = %v, want code %s", err, tt.want)
			}
		})
	}
}

func TestCheckInputsCandlesInAnotherTimeZone(t *testing.T) {
	zone := time.FixedZone("UTC-5", -5*3600)
	c := window(boundary, 6)
	for i := range c {
		c[i].OpenTime = c[i].OpenTime.In(zone)
	}
	if err := checkInputs(example(t), boundary, c); err != nil {
		t.Errorf("checkInputs = %v, want nil: times compare as instants", err)
	}
}
