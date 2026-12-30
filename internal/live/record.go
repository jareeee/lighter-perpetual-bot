package live

import (
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Record is what is stored of one boundary.
type Record struct {
	paper.Decision
	// Sized means that the fields after it are set.
	Sized        bool
	Target       int64 // the newest one, in steps
	TargetReason Reason
	Equity       float64 // what the target was worked out from
}

// Purpose is why an order is sent.
type Purpose string

// PurposeBoundary is an order that follows a decision.
const PurposeBoundary Purpose = "boundary"

// Outcome is what became of an order's transaction. It does not say whether
// the order filled.
type Outcome string

// The outcomes.
const (
	Executed Outcome = "executed"
	Failed   Outcome = "failed"  // it had no effect, but may have used up its nonce
	Expired  Outcome = "expired" // it never executed, and never will
)

// Intent is an order as it is stored before it is sent.
type Intent struct {
	ClientOrderID int64
	Purpose       Purpose
	Boundary      time.Time // zero unless the purpose is PurposeBoundary
	Attempt       int       // counts the orders of one boundary, from 1
	Position      int64     // before the order, in steps
	Order         Order
	Signed        Signed
	CreatedAt     time.Time
}

// Signed is what names an order's transaction. With it, what became of the
// order can be found out after a crash. It is zero in shadow, which signs
// nothing.
type Signed struct {
	Key     uint8 // the index of the API key
	Nonce   int64
	Hash    string
	Expires time.Time // on Lighter's clock; it never executes after this
}

// Trade is a fill together with the side of its order.
type Trade struct {
	Buy bool
	Fill
}

// Progress is how far an account has come, for a start of the bot.
type Progress struct {
	Last     Record // of the newest boundary; its Boundary is zero if there is none
	Attempts int    // how many orders it has led to
	Open     *Intent
	Trades   []Trade // all of the account's, oldest first
}
