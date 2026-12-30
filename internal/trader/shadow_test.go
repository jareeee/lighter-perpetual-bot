package trader

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

var (
	b0     = time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	market = lighter.Specs{MinInitialMargin: 0.1, MaintenanceMargin: 0.05, SizeDecimals: 2, PriceDecimals: 1, MinBase: 0.05, MinQuote: 10}
)

func TestShadow(t *testing.T) {
	ctx := t.Context()
	at := func(seconds int) time.Time { return b0.Add(time.Duration(seconds) * time.Second) }
	book := lighter.Book{At: at(5), Asks: []lighter.Level{{Price: 100.5, Size: 3}}, Bids: []lighter.Level{{Price: 100, Size: 3}}}
	var marks int
	var offline error
	s := NewShadow(market, 1000, []live.Trade{{Buy: true, Fill: live.Fill{Size: 200, Price: 1000}}, {Fill: live.Fill{Size: 200, Price: 1100}}},
		func(context.Context, time.Time) (lighter.Book, error) { return book, offline },
		func(context.Context, time.Time) (paper.Mark, error) {
			marks++
			return paper.Mark{Price: 110, At: at(20)}, offline
		})
	check := func(what string, after time.Time, want Account, reads int) {
		t.Helper()
		if got, err := s.Account(ctx, after); err != nil || got != want || marks != reads {
			t.Errorf("%s: %+v, %v, %d reads of the mark; want %+v, %d", what, got, err, marks, want, reads)
		}
	}
	check("the stored trades, flat", at(3), Account{Equity: 1020, At: at(3)}, 0)
	if _, err := s.Book(ctx, at(3)); err != nil {
		t.Fatal(err)
	}
	r, err := s.Place(ctx, live.Intent{ClientOrderID: 7, Order: live.Order{Buy: true, Size: 400, Price: 1010}})
	if err != nil || r.Outcome != live.Executed || !r.At.Equal(at(5)) || len(r.Fills) != 1 || r.Fills[0].Size != 300 {
		t.Errorf("Place = %+v, %v; want a fill of 300", r, err)
	}
	check("at the middle of the book", at(5), Account{Equity: 1019.25, Position: 300, At: at(5)}, 0) // 3 * (100.25 - 100.5)
	check("at a new mark", at(6), Account{Equity: 1048.5, Position: 300, At: at(20)}, 1)             // 3 * (110 - 100.5)

	offline = errors.New("offline")
	if got, err := s.Account(ctx, at(21)); !errors.Is(err, offline) {
		t.Errorf("without a mark: %+v, %v; want an error", got, err)
	}
	if got, err := s.Book(ctx, at(21)); !errors.Is(err, offline) {
		t.Errorf("without a book: %+v, %v; want an error", got, err)
	}
	if r, err := s.Recover(ctx, live.Intent{CreatedAt: at(9)}); err != nil || r.Outcome != live.Expired || !r.At.Equal(at(9)) || r.Fills != nil {
		t.Errorf("Recover = %+v, %v", r, err)
	}
}
