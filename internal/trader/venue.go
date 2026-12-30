// Package trader brings an account to the position that the strategy asks
// for, one boundary at a time. Shadow and live trading use the same code and
// differ only in the Venue.
package trader

import (
	"context"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
)

// Account is what a Venue shows of the account.
type Account struct {
	Equity   float64
	Position int64     // in steps, negative for a short
	At       time.Time // on Lighter's clock
}

// Result is what became of an order.
type Result struct {
	Outcome live.Outcome
	At      time.Time // on Lighter's clock
	Fills   []live.Fill
}

// Venue is where the orders go. Each read must be from after a moment on
// Lighter's clock, or be an error.
type Venue interface {
	Account(ctx context.Context, after time.Time) (Account, error)
	Book(ctx context.Context, after time.Time) (lighter.Book, error)
	// Sign returns the order with what will name its transaction. It is
	// stored before Place sends it.
	Sign(i live.Intent) (live.Intent, error)
	// Place sends an order that Sign returned and that is stored already. It
	// returns once the result is final. An error means that the result is
	// not known.
	Place(ctx context.Context, i live.Intent) (Result, error)
	// Recover returns what became of an order that was left without a
	// result, for example by a crash.
	Recover(ctx context.Context, i live.Intent) (Result, error)
}
