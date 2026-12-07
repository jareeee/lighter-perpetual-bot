package features

import (
	"errors"
	"math"
	"testing"
)

func TestReturnsDividesThenLogs(t *testing.T) {
	got := Returns([]float64{1000, 2000, 3000})
	want := []float64{math.Log(2000.0 / 1000.0), math.Log(3000.0 / 2000.0)}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("Returns = %v, want %v", got, want)
	}
	// Hand values, within the contract's tolerance: Log may differ by an
	// ulp between platforms.
	if math.Abs(got[0]-math.Ln2) > 1e-12 || math.Abs(got[1]-0.4054651081081644) > 1e-12 {
		t.Errorf("Returns = %v, want [ln 2, ln 1.5]", got)
	}
}

func TestReturnsShortInput(t *testing.T) {
	for _, closes := range [][]float64{nil, {2000}} {
		if got := Returns(closes); len(got) != 0 {
			t.Errorf("Returns(%v) = %v, want empty", closes, got)
		}
	}
}

func TestReturnsPropagateInfinities(t *testing.T) {
	// 1e300 / 1e-300 overflows to +Inf; 5e-324 / 1e300 underflows to 0.
	got := Returns([]float64{1e-300, 1e300, 5e-324})
	if len(got) != 2 {
		t.Fatalf("Returns = %v, want 2 returns", got)
	}
	if !math.IsInf(got[0], 1) || !math.IsInf(got[1], -1) {
		t.Errorf("Returns = %v, want [+Inf -Inf]", got)
	}
}

func TestCloseLogReturnLags(t *testing.T) {
	f, ok := Lookup("close_log_return")
	if !ok {
		t.Fatal("close_log_return is not registered")
	}
	// 5 closes give 4 returns; lag 1 is the newest, lag 4 the oldest.
	r := Returns([]float64{1000, 2000, 3000, 1500, 4500})
	for lag, want := range map[int]float64{1: math.Log(4500.0 / 1500.0), 3: math.Log(3000.0 / 2000.0), 4: math.Log(2000.0 / 1000.0)} {
		if got, err := f(r, lag); err != nil || got != want {
			t.Errorf("lag %d = %v, %v; want %v", lag, got, err, want)
		}
	}
	for _, lag := range []int{0, -1, 5} {
		if _, err := f(r, lag); !errors.Is(err, ErrLagOutOfRange) {
			t.Errorf("lag %d: error = %v, want ErrLagOutOfRange", lag, err)
		}
	}
	if _, err := f(nil, 1); !errors.Is(err, ErrLagOutOfRange) {
		t.Errorf("no returns: error = %v, want ErrLagOutOfRange", err)
	}
}

func TestLookupUnknownType(t *testing.T) {
	if _, ok := Lookup("close_return"); ok {
		t.Error("Lookup accepted an unregistered feature type")
	}
}
