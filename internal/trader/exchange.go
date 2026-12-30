package trader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/signer"
)

var (
	// ErrForeign means that the account is not what the bot's own fills lead
	// to: someone else traded it, or it was liquidated.
	ErrForeign = errors.New("the account differs from what the bot's own orders lead to")
	// ErrUnsettled means that Lighter answers, but that what it says does
	// not settle what became of an order.
	ErrUnsettled = errors.New("the result of the order cannot be settled")
)

const (
	orderLife = 30 * time.Second // from signing to expiry
	// proofDelay is how long after the expiry an order that Lighter does not
	// know counts as unknown. By its docs, a lookup can lag by several
	// seconds.
	proofDelay = 10 * time.Second
	patience   = 2 * time.Minute // for a result; well over the two above
	lag        = 30 * time.Second
	askEvery   = 2 * time.Second
)

// API is the part of lighter.Client that Exchange uses.
type API interface {
	Account(ctx context.Context, index int64, after time.Time) (lighter.Account, error)
	Book(ctx context.Context, marketID int, after time.Time) (lighter.Book, error)
	NextNonce(ctx context.Context, account int64, key uint8, after time.Time) (int64, error)
	Send(ctx context.Context, txType uint8, info string) (hash string, err error)
	Tx(ctx context.Context, hash string, after time.Time) (lighter.Tx, error)
	Order(ctx context.Context, token string, account, clientOrderID int64, after time.Time) (lighter.Order, bool, error)
	Trades(ctx context.Context, token string, account, orderID int64, after time.Time) ([]lighter.Trade, error)
}

// Signer is the part of signer.Key that Exchange uses.
type Signer interface {
	Order(marketID int, clientOrderID int64, o live.Order, nonce int64, expires time.Time) (signer.Tx, error)
	AuthToken(until time.Time) (string, error)
}

// Exchange is the Venue that sends orders to Lighter.
type Exchange struct {
	API      API
	Signer   Signer
	Index    int64 // of the account on Lighter; it must not be logged
	Key      uint8 // the index of the API key
	MarketID int
	Market   lighter.Specs
	Clock    settle.Clock
	Log      io.Writer
	// Position is what the stored fills lead to, in steps. The caller sets
	// it before each Step. After that, the results of orders change it.
	Position int64

	nonce  int64     // of the next transaction
	bookAt time.Time // of the newest order book
	tx     signer.Tx // signed and not yet sent
}

// Account reads the account, and the nonce for the next order. It is
// ErrForeign if the account does not come to have Position and no open
// order: then an order would build on something unknown.
func (e *Exchange) Account(ctx context.Context, after time.Time) (Account, error) {
	giveUp := e.Clock.Now().Add(lag)
	for {
		a, err := e.API.Account(ctx, e.Index, after)
		if err != nil {
			return Account{}, err
		}
		differs, err := e.differs(a)
		if err != nil {
			return Account{}, err
		}
		if differs == "" {
			if e.nonce, err = e.API.NextNonce(ctx, e.Index, e.Key, after); err != nil {
				return Account{}, err
			}
			return Account{Equity: a.Equity, Position: e.Position, At: a.At}, nil
		}
		if e.Clock.Now().After(giveUp) {
			return Account{}, fmt.Errorf("%w: %s", ErrForeign, differs)
		}
		if err := e.pause(ctx); err != nil {
			return Account{}, err
		}
	}
}

// differs says how the account differs from what the bot knows, if it does.
func (e *Exchange) differs(a lighter.Account) (string, error) {
	p, _ := a.In(e.MarketID)
	position, err := live.Steps(p.Size, e.Market)
	if err != nil {
		return "", err
	}
	for _, other := range a.Positions {
		if other.MarketID != e.MarketID && other.Size != 0 {
			return "a position in another market", nil
		}
	}
	if left := position - e.Position; left != 0 {
		return fmt.Sprintf("the position is off by %d steps", max(left, -left)), nil
	}
	if a.Orders != 0 {
		return fmt.Sprintf("%d open orders", a.Orders), nil
	}
	return "", nil
}

// Book reads the order book.
func (e *Exchange) Book(ctx context.Context, after time.Time) (lighter.Book, error) {
	b, err := e.API.Book(ctx, e.MarketID, after)
	if err == nil {
		e.bookAt = b.At
	}
	return b, err
}

// Sign signs an order with the nonce that Account read. It expires soon
// after the book that its price comes from.
func (e *Exchange) Sign(i live.Intent) (live.Intent, error) {
	if e.bookAt.IsZero() {
		return live.Intent{}, errors.New("trader: no order book was read")
	}
	expires := e.bookAt.Add(orderLife)
	tx, err := e.Signer.Order(e.MarketID, i.ClientOrderID, i.Order, e.nonce, expires)
	if err != nil {
		return live.Intent{}, err
	}
	e.tx = tx
	i.Signed = live.Signed{Key: e.Key, Nonce: e.nonce, Hash: tx.Hash, Expires: expires}
	return i, nil
}

// Place sends the order that was signed last, once. Whatever comes of the
// sending, only Recover can tell the result.
func (e *Exchange) Place(ctx context.Context, i live.Intent) (Result, error) {
	tx := e.tx
	e.tx = signer.Tx{}
	if tx.Hash == "" || tx.Hash != i.Signed.Hash {
		return Result{}, errors.New("trader: this order was not the last one signed")
	}
	if _, err := e.API.Send(ctx, tx.Type, tx.Info); err != nil {
		e.logf("order %d: sending: %v", i.ClientOrderID, err)
	}
	return e.Recover(ctx, i)
}

// Recover asks Lighter what became of an order until that is certain. It
// never sends anything. Its error is ErrUnsettled if the answers do not
// settle it. Any other error means that there was no answer or that ctx
// ended, and that it can be asked again later.
func (e *Exchange) Recover(ctx context.Context, i live.Intent) (Result, error) {
	giveUp := e.Clock.Now().Add(patience)
	for {
		r, err := e.result(ctx, i)
		if err == nil {
			for _, f := range r.Fills {
				if i.Order.Buy {
					e.Position += f.Size
				} else {
					e.Position -= f.Size
				}
			}
			return r, nil
		}
		if e.Clock.Now().After(giveUp) && ctx.Err() == nil {
			if !lighter.Transient(err) && !errors.Is(err, ErrUnsettled) {
				err = fmt.Errorf("%w: %w", ErrUnsettled, err) // an answer that makes no sense
			}
			return Result{}, err
		}
		if err := e.pause(ctx); err != nil {
			return Result{}, err
		}
	}
}

// result asks once. An error is not final.
func (e *Exchange) result(ctx context.Context, i live.Intent) (Result, error) {
	// An old response does no harm here: a result does not change any more,
	// and that there is none counts only by the time of the response.
	tx, err := e.API.Tx(ctx, i.Signed.Hash, time.Time{})
	if err != nil {
		return Result{}, err
	}
	switch {
	case tx.Status == lighter.TxExecuted:
		return e.fills(ctx, i, tx.At)
	case tx.Status == lighter.TxFailed:
		e.logf("order %d: failed: %s", i.ClientOrderID, tx.Reason)
		return Result{Outcome: live.Failed, At: tx.At}, nil
	case !tx.At.After(i.Signed.Expires.Add(proofDelay)):
		return Result{}, fmt.Errorf("the transaction is %s and may still execute", tx.Status)
	}
	nonce, err := e.API.NextNonce(ctx, e.Index, i.Signed.Key, i.Signed.Expires)
	if err != nil {
		return Result{}, err
	}
	if tx.Status == lighter.TxNotFound && nonce <= i.Signed.Nonce {
		return Result{Outcome: live.Expired, At: tx.At}, nil
	}
	return Result{}, fmt.Errorf("%w: it has expired, its transaction is %s, and the next nonce is %d after its own", ErrUnsettled, tx.Status, nonce-i.Signed.Nonce)
}

// fills reads what an executed order has filled. It returns all of it or an
// error, never a part.
func (e *Exchange) fills(ctx context.Context, i live.Intent, now time.Time) (Result, error) {
	token, err := e.Signer.AuthToken(now.Add(10 * time.Minute))
	if err != nil {
		return Result{}, err
	}
	o, found, err := e.API.Order(ctx, token, e.Index, i.ClientOrderID, time.Time{})
	if err != nil {
		return Result{}, err
	}
	if !found || o.Open || o.MarketID != e.MarketID {
		return Result{}, fmt.Errorf("%w: its transaction is executed, but the order is missing, open or in another market", ErrUnsettled)
	}
	filled, err := live.Steps(o.Filled, e.Market)
	if err != nil {
		return Result{}, err
	}
	r := Result{Outcome: live.Executed, At: later(now, o.At)}
	if filled == 0 {
		return r, nil
	}
	trades, err := e.API.Trades(ctx, token, e.Index, o.ID, time.Time{})
	if err != nil {
		return Result{}, err
	}
	left := filled
	for _, t := range slices.Backward(trades) { // oldest first
		size, err := live.Steps(t.Size, e.Market)
		if err != nil {
			return Result{}, err
		}
		price, err := live.Ticks(t.Price, e.Market)
		if err != nil {
			return Result{}, err
		}
		beyond := price < i.Order.Price
		if i.Order.Buy {
			beyond = price > i.Order.Price
		}
		if t.MarketID != e.MarketID || t.Buy != i.Order.Buy || beyond {
			return Result{}, fmt.Errorf("%w: a trade does not fit the order", ErrUnsettled)
		}
		left -= size
		r.Fills = append(r.Fills, live.Fill{TradeID: t.ID, At: t.At, Size: size, Price: price, Fee: t.Fee})
		r.At = later(r.At, t.At)
	}
	if left != 0 || filled > i.Order.Size {
		return Result{}, fmt.Errorf("%w: it filled %d of %d steps, and its trades add up to %d", ErrUnsettled, filled, i.Order.Size, filled-left)
	}
	return r, nil
}

func (e *Exchange) pause(ctx context.Context) error {
	return e.Clock.WaitUntil(ctx, e.Clock.Now().Add(askEvery))
}

func (e *Exchange) logf(format string, args ...any) {
	fmt.Fprintf(e.Log, format+"\n", args...)
}
