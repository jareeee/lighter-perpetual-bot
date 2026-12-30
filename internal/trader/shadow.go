package trader

import (
	"context"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Shadow is a Venue without an exchange. Its orders fill at once from the
// real order book that they were priced from, so a move of the market while
// an order is on its way is not in the result.
type Shadow struct {
	market   lighter.Specs
	readBook func(ctx context.Context, after time.Time) (lighter.Book, error)
	readMark func(ctx context.Context, after time.Time) (paper.Mark, error)
	account  live.Virtual
	book     lighter.Book
	// Mark is what the position is valued at. The caller sets it to the one
	// that came with the decision. After that it is the middle of the book.
	Mark paper.Mark
}

// NewShadow returns the account that started with initial and made trades.
func NewShadow(market lighter.Specs, initial float64, trades []live.Trade,
	readBook func(ctx context.Context, after time.Time) (lighter.Book, error),
	readMark func(ctx context.Context, after time.Time) (paper.Mark, error)) *Shadow {
	s := &Shadow{market: market, readBook: readBook, readMark: readMark, account: live.Virtual{Initial: initial}}
	for _, t := range trades {
		s.account.Apply(t.Buy, t.Fill)
	}
	return s
}

// Account values the position at Mark, or at a new mark price if that one is
// too old. A flat account needs neither.
func (s *Shadow) Account(ctx context.Context, after time.Time) (Account, error) {
	if s.account.Position == 0 {
		return Account{Equity: s.account.Equity(0, s.market), At: after}, nil
	}
	if s.Mark.At.Before(after) {
		mark, err := s.readMark(ctx, after)
		if err != nil {
			return Account{}, err
		}
		s.Mark = mark
	}
	return Account{Equity: s.account.Equity(s.Mark.Price, s.market), Position: s.account.Position, At: s.Mark.At}, nil
}

// Book reads the order book.
func (s *Shadow) Book(ctx context.Context, after time.Time) (lighter.Book, error) {
	b, err := s.readBook(ctx, after)
	if err != nil {
		return lighter.Book{}, err
	}
	s.book = b
	if len(b.Asks) > 0 && len(b.Bids) > 0 {
		s.Mark = paper.Mark{Price: (b.Asks[0].Price + b.Bids[0].Price) / 2, At: b.At}
	}
	return b, nil
}

// Sign has nothing to add: there is no transaction.
func (s *Shadow) Sign(i live.Intent) (live.Intent, error) { return i, nil }

// Place fills the order from the book that was read last.
func (s *Shadow) Place(_ context.Context, i live.Intent) (Result, error) {
	fills, err := live.Match(i.ClientOrderID, i.Order, s.book, s.market)
	if err != nil {
		return Result{}, err
	}
	for _, f := range fills {
		s.account.Apply(i.Order.Buy, f)
	}
	return Result{Outcome: live.Executed, At: s.book.At, Fills: fills}, nil
}

// Recover reports that the order was never sent: a fill would be stored
// together with its result.
func (s *Shadow) Recover(_ context.Context, i live.Intent) (Result, error) {
	return Result{Outcome: live.Expired, At: i.CreatedAt}, nil
}
