package paper

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// State is an account and how far the engine has brought it.
type State struct {
	Account
	// CheckedTo is the hour up to which funding is paid and liquidation is
	// checked. It is a full hour. A new account starts at the hour it was
	// made in.
	CheckedTo time.Time
	// LastBoundary is the newest boundary handled, with or without a
	// decision. It is zero before the first.
	LastBoundary time.Time
}

// Equal reports whether two states are the same, in any time zone.
func (s State) Equal(o State) bool {
	return s.Wallet == o.Wallet && s.CheckedTo.Equal(o.CheckedTo) && s.LastBoundary.Equal(o.LastBoundary) &&
		s.Position.Direction == o.Position.Direction && s.Position.Quantity == o.Position.Quantity &&
		s.Position.Entry == o.Position.Entry && s.Position.OpenedAt.Equal(o.Position.OpenedAt)
}

// Hour is what happened to the market in one full hour.
type Hour struct {
	Start     time.Time
	Low, High float64         // of the trades: Lighter has no mark history
	NoTrades  bool            // Low and High are not set
	Funding   lighter.Funding // the payment at the hour's end
}

// Mark is the mark price at a moment.
type Mark struct {
	Price float64
	At    time.Time
}

// Valuation is what the account was worth at a moment.
type Valuation struct {
	Mark
	Wallet     float64
	Unrealized float64
}

// Decision is the outcome of one boundary.
type Decision struct {
	Boundary time.Time
	// Reason says why there is no decision. If it is set, the fields after
	// it are not used.
	Reason    string
	Direction int
	Close     float64   // the settled close, for the record
	Price     float64   // the fill price: the last trade after the close settled
	At        time.Time // when Lighter gave that price
}

// Events is what a step did, for the store.
type Events struct {
	Fundings  []FundingEvent
	Fills     []Fill
	Valuation *Valuation
	Decision  *Decision
	// TooSmall means the decision was to open a position, but the wallet
	// cannot pay for the market's smallest order.
	TooSmall bool
}

// Advance brings the account up to mark. It goes through hours, the full
// hours from CheckedTo on: first the hour's range against the liquidation
// price, then the payment at its end. Then it checks the mark itself, which
// must be from the hour after them: a later one could liquidate a position
// that still has a payment to make.
//
// The hour a position was opened in counts in full, so a wick in the seconds
// before the open can liquidate it. That errs on the early side, like the
// use of trade prices.
func (s State) Advance(r Rules, hours []Hour, mark Mark) (State, Events, error) {
	next := s
	var ev Events
	if err := checkPrice(mark.Price); err != nil {
		return s, Events{}, fmt.Errorf("mark: %w", err)
	}
	for _, h := range hours {
		end := h.Start.Add(time.Hour)
		// A hole would skip a payment for good.
		if !h.Start.Equal(next.CheckedTo) || !h.Funding.Time.Equal(end) {
			return s, Events{}, fmt.Errorf("paper: want the hour from %s, got %s with the payment at %s",
				next.CheckedTo.Format(time.RFC3339), h.Start.Format(time.RFC3339), h.Funding.Time.Format(time.RFC3339))
		}
		if !h.NoTrades && !(h.Low > 0 && h.Low <= h.High) || math.IsInf(h.High, 0) || math.IsNaN(h.Funding.LongPays) || math.IsInf(h.Funding.LongPays, 0) {
			return s, Events{}, fmt.Errorf("paper: the hour from %s has the range %v to %v and the payment %v",
				h.Start.Format(time.RFC3339), h.Low, h.High, h.Funding.LongPays)
		}
		if !h.NoTrades {
			next.liquidate(r, h.Low, h.High, end, &ev)
		}
		var paid FundingEvent
		var ok bool
		if next.Account, paid, ok = next.PayFunding(h.Funding); ok {
			ev.Fundings = append(ev.Fundings, paid)
		}
		next.CheckedTo = end
	}
	if !inHour(mark.At, next.CheckedTo) || mark.At.Before(next.Position.OpenedAt) {
		return s, Events{}, fmt.Errorf("paper: the mark of %s is not from the hour after %s, or older than the position",
			mark.At.Format(time.RFC3339), next.CheckedTo.Format(time.RFC3339))
	}
	next.liquidate(r, mark.Price, mark.Price, mark.At, &ev)
	ev.Valuation = &Valuation{Mark: mark, Wallet: next.Wallet, Unrealized: next.Position.PnL(mark.Price)}
	return next, ev, nil
}

// inHour reports whether t is in the hour that starts at start.
func inHour(t, start time.Time) bool {
	return !t.Before(start) && t.Before(start.Add(time.Hour))
}

func (s *State) liquidate(r Rules, low, high float64, at time.Time, ev *Events) {
	var fill Fill
	var ok bool
	if s.Account, fill, ok = s.Liquidate(r, low, high, at); ok {
		ev.Fills = append(ev.Fills, fill)
	}
}

// Decide applies the outcome of a boundary. A decision closes any position
// and opens the new one at the same price, even in the same direction, which
// resizes it to the wallet. Without a decision the position stays.
//
// The account must have been advanced to the boundary first, with a mark no
// later than the fill: the outgoing position pays the funding there. The fill
// must come within the hour, before the next payment.
func (s State) Decide(r Rules, d Decision) (State, Events, error) {
	if !d.Boundary.After(s.LastBoundary) {
		return s, Events{}, fmt.Errorf("paper: boundary %s is already handled", d.Boundary.Format(time.RFC3339))
	}
	next, ev := s, Events{Decision: &d}
	next.LastBoundary = d.Boundary
	if d.Reason != "" {
		return next, ev, nil
	}
	if !s.CheckedTo.Equal(d.Boundary) || !inHour(d.At, d.Boundary) {
		return s, Events{}, fmt.Errorf("paper: the account is at %s, not at the boundary %s, or the fill at %s is not in the hour after it",
			s.CheckedTo.Format(time.RFC3339), d.Boundary.Format(time.RFC3339), d.At.Format(time.RFC3339))
	}
	if err := checkPrice(d.Price); err != nil {
		return s, Events{}, fmt.Errorf("fill: %w", err)
	}
	if next.Position.Direction != 0 {
		a, fill, err := next.Close(r, d.Price, d.At)
		if err != nil {
			return s, Events{}, err
		}
		next.Account, ev.Fills = a, append(ev.Fills, fill)
	}
	if d.Direction != 0 {
		a, fill, err := next.Open(r, d.Direction, d.Price, d.At)
		switch {
		case errors.Is(err, ErrTooSmall):
			ev.TooSmall = true
		case err != nil:
			return s, Events{}, err
		default:
			next.Account, ev.Fills = a, append(ev.Fills, fill)
		}
	}
	return next, ev, nil
}
