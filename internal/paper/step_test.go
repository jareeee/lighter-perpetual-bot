package paper

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// hour is the n-th hour after t0, with a range and a payment.
func hour(n int, low, high, longPays float64) Hour {
	start := t0.Add(time.Duration(n) * time.Hour)
	return Hour{Start: start, Low: low, High: high, Funding: lighter.Funding{Time: start.Add(time.Hour), LongPays: longPays}}
}

func markAt(after time.Duration, price float64) Mark { return Mark{Price: price, At: t0.Add(after)} }

// holding is a long or short of 10 at 100 opened 15 seconds after t0.
func holding(direction int, wallet float64) State {
	return State{CheckedTo: t0, LastBoundary: t0, Account: Account{Wallet: wallet,
		Position: Position{Direction: direction, Quantity: 10, Entry: 100, OpenedAt: t0.Add(15 * time.Second)}}}
}

func TestAdvance(t *testing.T) {
	type fill struct {
		action Action
		at     time.Duration
	}
	tests := []struct {
		name       string
		start      State
		hours      []Hour
		mark       Mark
		wallet     float64
		unrealized float64
		payments   []float64
		fills      []fill
	}{
		{"no full hour yet", holding(1, 1000), nil, markAt(30*time.Minute, 103), 1000, 30, nil, nil},
		{"a long pays two hours", holding(1, 1000), []Hour{hour(0, 99, 101, 0.5), hour(1, 99, 101, 0.25)}, markAt(2*time.Hour, 98), 992.5, -20, []float64{5, 2.5}, nil},
		{"a short receives", holding(-1, 1000), []Hour{hour(0, 99, 101, 0.5)}, markAt(time.Hour, 98), 1005, 20, []float64{-5}, nil},
		{"flat", State{CheckedTo: t0, Account: Account{Wallet: 1000}}, []Hour{hour(0, 1, 1e6, 0.5)}, markAt(time.Hour, 98), 1000, 0, nil, nil},
		// Liquidated at 80 with a margin of 40 left and a fee of 8.
		{"a wick liquidates before that hour's payment", holding(1, 240), []Hour{hour(0, 99, 101, 0), hour(1, 79, 101, 0.5), hour(2, 1, 101, 0.5)}, markAt(3*time.Hour, 100), 32, 0, []float64{0}, []fill{{Liquidated, 2 * time.Hour}}},
		{"an hour without trades still has a payment", holding(1, 240), []Hour{{Start: t0, NoTrades: true, Funding: lighter.Funding{Time: t0.Add(time.Hour), LongPays: 0.5}}},
			markAt(time.Hour, 100), 235, 0, []float64{5}, nil},
		{"the mark liquidates", holding(1, 240), []Hour{hour(0, 99, 101, 0)}, markAt(65*time.Minute, 79), 240 - 210 - 7.9, 0, []float64{0}, []fill{{Liquidated, 65 * time.Minute}}},
		// A payment of 100 leaves 140, which moves the price to 86/0.95 = 90.5.
		{"funding moves the liquidation price", holding(1, 240), []Hour{hour(0, 90, 101, 10), hour(1, 90, 101, 0)}, markAt(2*time.Hour, 100), 10 * 86 / 0.95 * 0.04, 0, []float64{100}, []fill{{Liquidated, 2 * time.Hour}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ev, err := tt.start.Advance(rules(), tt.hours, tt.mark)
			if err != nil {
				t.Fatal(err)
			}
			if want := t0.Add(time.Duration(len(tt.hours)) * time.Hour); !near(got.Wallet, tt.wallet) || !got.CheckedTo.Equal(want) || !got.LastBoundary.Equal(tt.start.LastBoundary) {
				t.Errorf("state = %+v, want wallet %v, checked to %v", got, tt.wallet, want)
			}
			var payments []float64
			for _, f := range ev.Fundings {
				payments = append(payments, f.Payment)
			}
			var fills []fill
			for _, f := range ev.Fills {
				fills = append(fills, fill{f.Action, f.At.Sub(t0)})
			}
			if !reflect.DeepEqual(payments, tt.payments) || !reflect.DeepEqual(fills, tt.fills) {
				t.Errorf("payments %v, fills %v; want %v, %v", payments, fills, tt.payments, tt.fills)
			}
			if open := got.Position.Direction != 0; open != (tt.start.Position.Direction != 0 && tt.fills == nil) {
				t.Errorf("position after = %+v", got.Position)
			}
			if v := ev.Valuation; v == nil || v.Mark != tt.mark || v.Wallet != got.Wallet || !near(v.Unrealized, tt.unrealized) {
				t.Errorf("valuation = %+v, want mark %+v, unrealized %v", v, tt.mark, tt.unrealized)
			}
		})
	}
}

func TestAdvanceRefuses(t *testing.T) {
	late := hour(0, 99, 101, 0.5)
	late.Funding.Time = late.Funding.Time.Add(time.Hour)
	tests := []struct {
		name  string
		hours []Hour
		mark  Mark
		want  string
	}{
		{"a missing first hour", []Hour{hour(1, 99, 101, 0)}, markAt(2*time.Hour, 100), "want the hour from"},
		{"a hole", []Hour{hour(0, 99, 101, 0), hour(2, 99, 101, 0)}, markAt(3*time.Hour, 100), "want the hour from"},
		{"an hour twice", []Hour{hour(0, 99, 101, 1), hour(0, 99, 101, 1)}, markAt(2*time.Hour, 100), "want the hour from"},
		{"another hour's payment", []Hour{late}, markAt(time.Hour, 100), "with the payment at"},
		{"low above high", []Hour{hour(0, 101, 99, 0)}, markAt(time.Hour, 100), "range"},
		{"no range", []Hour{hour(0, 0, 0, 0)}, markAt(time.Hour, 100), "range"},
		{"no high", []Hour{hour(0, 99, math.Inf(1), 0)}, markAt(time.Hour, 100), "range"},
		{"no payment", []Hour{hour(0, 99, 101, math.NaN())}, markAt(time.Hour, 100), "payment"},
		{"mark older than the hours", []Hour{hour(0, 99, 101, 0)}, markAt(59*time.Minute, 100), "not from the hour"},
		{"mark an hour too late", []Hour{hour(0, 99, 101, 0)}, markAt(2*time.Hour, 100), "not from the hour"},
		{"mark older than the position", nil, markAt(time.Second, 100), "older than the position"},
		{"no mark", nil, markAt(time.Minute, 0), "mark"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := holding(1, 1000)
			got, ev, err := start.Advance(rules(), tt.hours, tt.mark)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
			if got != start || !reflect.DeepEqual(ev, Events{}) {
				t.Errorf("got %+v, %+v; want nothing changed", got, ev)
			}
		})
	}
}

func TestDecide(t *testing.T) {
	boundary := t0.Add(12 * time.Hour)
	at := boundary.Add(15 * time.Second)
	// held is a long of 10 at 100, up to the boundary. Closing it at 110
	// gains 100 and costs 1.1, which leaves 1098.9.
	held := holding(1, 1000)
	held.CheckedTo = boundary
	flat := State{CheckedTo: boundary, Account: Account{Wallet: 1000}}
	tests := []struct {
		name     string
		start    State
		d        Decision
		actions  []Action
		position Position
		wallet   float64
		tooSmall bool
	}{
		// 1098.9/110 = 9.99, and that costs another 1.0989.
		{"the same direction resizes", held, Decision{Direction: 1}, []Action{Closed, Opened}, Position{1, 9.99, 110, at}, 1097.8011, false},
		{"a flip", held, Decision{Direction: -1}, []Action{Closed, Opened}, Position{-1, 9.99, 110, at}, 1097.8011, false},
		{"to flat", held, Decision{Direction: 0}, []Action{Closed}, Position{}, 1098.9, false},
		{"from flat", flat, Decision{Direction: 1}, []Action{Opened}, Position{1, 9.09, 110, at}, 999.0001, false},
		{"flat stays flat", flat, Decision{Direction: 0}, nil, Position{}, 1000, false},
		{"no decision keeps the position", held, Decision{Reason: "gap"}, nil, held.Position, 1000, false},
		{"too small to open", State{CheckedTo: boundary, Account: Account{Wallet: 5}}, Decision{Direction: 1}, nil, Position{}, 5, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.d.Boundary = boundary
			if tt.d.Reason == "" {
				tt.d.Close, tt.d.Price, tt.d.At = 109, 110, at
			}
			got, ev, err := tt.start.Decide(rules(), tt.d)
			if err != nil {
				t.Fatal(err)
			}
			var actions []Action
			for _, f := range ev.Fills {
				actions = append(actions, f.Action)
				if f.Price != 110 || !f.At.Equal(at) {
					t.Errorf("fill = %+v, want price 110 at %v", f, at)
				}
			}
			if !reflect.DeepEqual(actions, tt.actions) || got.Position != tt.position || !near(got.Wallet, tt.wallet) || ev.TooSmall != tt.tooSmall {
				t.Errorf("got %v, %+v, too small %v; want %v, %+v, wallet %v, %v", actions, got.Account, ev.TooSmall, tt.actions, tt.position, tt.wallet, tt.tooSmall)
			}
			if !got.LastBoundary.Equal(boundary) || got.CheckedTo != tt.start.CheckedTo || ev.Decision == nil || *ev.Decision != tt.d {
				t.Errorf("state %+v, decision %+v", got, ev.Decision)
			}
			if _, _, err := got.Decide(rules(), tt.d); err == nil {
				t.Error("the same boundary was handled twice")
			}
		})
	}
}

func TestDecideRefuses(t *testing.T) {
	boundary := t0.Add(12 * time.Hour)
	good := Decision{Boundary: boundary, Direction: 1, Price: 110, At: boundary.Add(time.Second)}
	tests := []struct {
		name      string
		checkedTo time.Time
		change    func(*Decision)
		want      string
	}{
		{"funding not up to date", boundary.Add(-time.Hour), func(*Decision) {}, "not at the boundary"},
		{"account already past the boundary", boundary.Add(time.Hour), func(d *Decision) { d.At = boundary.Add(time.Hour) }, "not at the boundary"},
		{"fill after the next payment", boundary, func(d *Decision) { d.At = boundary.Add(time.Hour) }, "not in the hour"},
		{"fill before the boundary", boundary, func(d *Decision) { d.At = boundary.Add(-time.Second) }, "not in the hour"},
		{"no price", boundary, func(d *Decision) { d.Price = 0 }, "price"},
		{"bad direction", boundary, func(d *Decision) { d.Direction = 2 }, "direction"},
		{"an older boundary", boundary, func(d *Decision) { d.Boundary = t0 }, "already handled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, d := holding(1, 1000), good
			start.CheckedTo = tt.checkedTo
			tt.change(&d)
			got, ev, err := start.Decide(rules(), d)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
			if got != start || !reflect.DeepEqual(ev, Events{}) {
				t.Errorf("got %+v, %+v; want nothing changed", got, ev)
			}
		})
	}
}
