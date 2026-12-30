package live

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

var now = time.Date(2026, 1, 2, 4, 0, 30, 0, time.UTC)

func TestMatch(t *testing.T) {
	book := lighter.Book{At: now,
		Asks: []lighter.Level{{Price: 100.2, Size: 1}, {Price: 100.2, Size: 2}, {Price: 100.5, Size: 4}, {Price: 101.3, Size: 50}},
		Bids: []lighter.Level{{Price: 100.1, Size: 1.5}, {Price: 99.1, Size: 1}, {Price: 99, Size: 50}},
	}
	fill := func(id, size, price int64) Fill { return Fill{TradeID: id, At: now, Size: size, Price: price} }
	tests := []struct {
		name string
		o    Order
		want []Fill
	}{
		{"part of the best order", Order{Buy: true, Size: 50, Price: 1012}, []Fill{fill(7000, 50, 1002)}},
		{"two orders at one price", Order{Buy: true, Size: 250, Price: 1012}, []Fill{fill(7000, 250, 1002)}},
		{"two prices", Order{Buy: true, Size: 500, Price: 1012}, []Fill{fill(7000, 300, 1002), fill(7001, 200, 1005)}},
		{"up to the worst price", Order{Buy: true, Size: 5000, Price: 1012}, []Fill{fill(7000, 300, 1002), fill(7001, 400, 1005)}},
		{"at the worst price", Order{Buy: true, Size: 5000, Price: 1013}, []Fill{fill(7000, 300, 1002), fill(7001, 400, 1005), fill(7002, 4300, 1013)}},
		{"a sale down to the worst price", Order{Size: 5000, Price: 991}, []Fill{fill(7000, 150, 1001), fill(7001, 100, 991)}},
		{"more than the book has", Order{Size: 9000, Price: 1}, []Fill{fill(7000, 150, 1001), fill(7001, 100, 991), fill(7002, 5000, 990)}},
		{"nothing at that price", Order{Buy: true, Size: 100, Price: 1001}, nil},
		{"nothing to sell to", Order{Size: 100, Price: 1002}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Match(7, tt.o, book, market)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Match = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
	if got, err := Match(7, Order{Buy: true, Size: 1, Price: 1012}, lighter.Book{}, market); err != nil || got != nil {
		t.Errorf("an empty book gives %+v, %v", got, err)
	}
	for _, bad := range []lighter.Level{{Price: 100.25, Size: 1}, {Price: 100.2, Size: 0.005}} {
		if got, err := Match(7, Order{Buy: true, Size: 1, Price: 1012}, lighter.Book{Asks: []lighter.Level{bad}}, market); err == nil {
			t.Errorf("%+v gives %+v, want an error", bad, got)
		}
	}
}

func TestVirtual(t *testing.T) {
	v := Virtual{Initial: 1000}
	check := func(what string, position int64, mark, equity float64) {
		t.Helper()
		if got := v.Equity(mark, market); v.Position != position || math.Abs(got-equity) > 1e-9 {
			t.Errorf("%s: position %d and equity %v, want %d and %v", what, v.Position, got, position, equity)
		}
	}
	check("new", 0, 100, 1000)
	v.Apply(true, Fill{Size: 1000, Price: 1000}) // buys 10 at 100
	check("open long", 1000, 100, 1000)
	check("price up by 5", 1000, 105, 1050)
	v.Apply(true, Fill{Size: 500, Price: 1100}) // 5 more at 110
	check("grown", 1500, 110, 1100)
	v.Apply(false, Fill{Size: 1500, Price: 1080}) // sells 15 at 108
	check("closed", 0, 555, 1070)                 // 10 * 8 - 5 * 2
	v.Apply(false, Fill{Size: 200, Price: 1080})
	check("open short", -200, 100, 1086) // 2 * 8
	v.Apply(true, Fill{Size: 50, Price: 1000})
	check("shrunk", -150, 118, 1059) // 0.5 * 8 - 1.5 * 10, on 1070
}
