package candles

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

const h4 = 4 * time.Hour

var day = time.Date(2030, 1, 10, 0, 0, 0, 0, time.UTC)

// source returns n dummy 4h candles from first on. Candle i closes at
// 100+i.
func source(first time.Time, n int) []lighter.Candle {
	out := make([]lighter.Candle, n)
	for i := range out {
		p := 100 + float64(i)
		out[i] = lighter.Candle{OpenTime: first.Add(time.Duration(i) * h4), Open: p - 1, High: p + 2, Low: p - 3, Close: p, BaseVolume: 1, QuoteVolume: p, LastTradeID: int64(i)}
	}
	return out
}

func TestBuild12HMergesAWindow(t *testing.T) {
	open := day.Add(16 * time.Hour)
	got, err := Build12H([]lighter.Candle{
		{OpenTime: open, Open: 10, High: 12, Low: 9, Close: 11, BaseVolume: 1, QuoteVolume: 11, LastTradeID: 5},
		{OpenTime: open.Add(h4), Open: 11, High: 15, Low: 10, Close: 14, BaseVolume: 2, QuoteVolume: 28, LastTradeID: 8},
		{OpenTime: open.Add(2 * h4), Open: 14, High: 14, Low: 7, Close: 8, BaseVolume: 4, QuoteVolume: 32, LastTradeID: 9},
	}, 16)
	want := lighter.Candle{OpenTime: open, Open: 10, High: 15, Low: 7, Close: 8, BaseVolume: 7, QuoteVolume: 71, LastTradeID: 9}
	if err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("Build12H = %+v, %v; want %+v", got, err, want)
	}
}

func TestBuild12HWindows(t *testing.T) {
	at := func(hours int) time.Time { return day.Add(time.Duration(hours) * time.Hour) }
	without := func(s []lighter.Candle, i int) []lighter.Candle { return slices.Delete(s, i, i+1) }
	tests := []struct {
		name      string
		source    []lighter.Candle
		startHour int
		want      []time.Time // open times
		closes    []float64
	}{
		{"one day, across midnight", source(at(4), 6), 16, []time.Time{at(4), at(16)}, []float64{102, 105}},
		{"start hour 4 gives the same windows", source(at(4), 6), 4, []time.Time{at(4), at(16)}, []float64{102, 105}},
		{"start hour 0", source(at(0), 6), 0, []time.Time{at(0), at(12)}, []float64{102, 105}},
		{"start hour 20", source(at(8), 6), 20, []time.Time{at(8), at(20)}, []float64{102, 105}},
		{"partial windows at both ends", source(at(0), 6), 16, []time.Time{at(4)}, []float64{103}},
		{"first of a window missing", without(source(at(4), 9), 3), 16, []time.Time{at(4), at(28)}, []float64{102, 108}},
		{"middle of a window missing", without(source(at(4), 9), 4), 16, []time.Time{at(4), at(28)}, []float64{102, 108}},
		{"last of a window missing", without(source(at(4), 9), 5), 16, []time.Time{at(4), at(28)}, []float64{102, 108}},
		{"whole window missing", slices.Delete(source(at(4), 9), 3, 6), 16, []time.Time{at(4), at(28)}, []float64{102, 108}},
		{"too few candles", source(at(4), 2), 16, nil, nil},
		{"no candles", nil, 16, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Build12H(tt.source, tt.startHour)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d candles %+v, want %d", len(got), got, len(tt.want))
			}
			for i, c := range got {
				if !c.OpenTime.Equal(tt.want[i]) || c.Close != tt.closes[i] {
					t.Errorf("candle %d opens at %v and closes at %v, want %v and %v", i, c.OpenTime, c.Close, tt.want[i], tt.closes[i])
				}
			}
		})
	}
}

func TestBuild12HDoesNotChangeSource(t *testing.T) {
	in := source(day.Add(4*time.Hour), 6)
	before := slices.Clone(in)
	if _, err := Build12H(in, 16); err != nil || !slices.Equal(in, before) {
		t.Errorf("source changed to %+v (error %v)", in, err)
	}
}

func TestBuild12HRejects(t *testing.T) {
	good := source(day, 3)
	offGrid := source(day.Add(time.Hour), 3)
	swapped := []lighter.Candle{good[1], good[0], good[2]}
	tests := []struct {
		name      string
		source    []lighter.Candle
		startHour int
		want      string
	}{
		{"start hour too large", good, 24, "not in 0..23"},
		{"start hour negative", good, -4, "not in 0..23"},
		{"start hour off the 4h grid", good, 6, "cannot be built from 4h"},
		{"source off the 4h grid", offGrid, 16, "off the 4h grid"},
		{"unsorted", swapped, 16, "does not open after"},
		{"duplicate", []lighter.Candle{good[0], good[0], good[1]}, 16, "does not open after"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Build12H(tt.source, tt.startHour); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}
