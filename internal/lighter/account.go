package lighter

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// ErrStale means that a response is not provably from after the moment the
// caller asked for. Lighter's CDN can answer with an old one.
var ErrStale = errors.New("the response may be stale")

// cacheLife is longer than Lighter's CDN keeps an account or an order book.
// On 2026-12-30 no copy lived for a second. That is also why it could not be
// seen whether a copy keeps its Date header or gets a new one.
const cacheLife = 2 * time.Second

// checkFresh returns ErrStale unless a response with the Date header at is
// from after after, even if the CDN gave an old copy a new date. A zero after
// accepts any response.
func checkFresh(at, after time.Time) error {
	if at.IsZero() {
		return errors.New("the response has no valid Date header")
	}
	if !after.IsZero() && !at.After(after.Add(cacheLife)) {
		return fmt.Errorf("%w: it is of %s, want one from more than %s after %s", ErrStale,
			at.UTC().Format(time.RFC3339), cacheLife, after.UTC().Format(time.RFC3339Nano))
	}
	return nil
}

// Account is what Lighter shows of an account to anyone who knows its index.
type Account struct {
	// Equity is the collateral plus the unrealized PnL at the mark price.
	// Isolated positions have margin of their own that is not in it.
	Equity float64
	// Positions has a row for each market the account has used, so its Size
	// can be 0.
	Positions []Position
	// Orders counts the open orders in all markets. Pending are those of
	// them that wait for a trigger, such as a stop-loss.
	Orders, Pending int
	// Unified means that spot balances count as margin.
	Unified bool
	At      time.Time // when Lighter produced the response
	// ChangedAt is the account's transaction_time. The docs do not say
	// what it covers.
	ChangedAt time.Time
}

// Position is an account's position and settings in one market.
type Position struct {
	MarketID int
	Size     float64 // in the base asset; negative for a short
	Entry    float64 // the average; not set if Size is 0
	Isolated bool
	// InitialMargin is the account's leverage setting, as a fraction of
	// notional and rounded to 0.0001. It is 0 if Lighter gives none.
	InitialMargin float64
}

// In returns the account's position in a market, and false if the account
// has never used the market.
func (a Account) In(marketID int) (Position, bool) {
	for _, p := range a.Positions {
		if p.MarketID == marketID {
			return p, true
		}
	}
	return Position{MarketID: marketID}, false
}

type wireAccount struct {
	Index     *int64         `json:"account_index"`
	Equity    string         `json:"cross_asset_value"`
	Orders    *int           `json:"total_order_count"`
	Pending   *int           `json:"pending_order_count"`
	Mode      *int           `json:"account_trading_mode"`
	ChangedAt int64          `json:"transaction_time"` // microseconds
	Positions []wirePosition `json:"positions"`
}

type wirePosition struct {
	MarketID      *int   `json:"market_id"`
	Sign          int    `json:"sign"`
	Size          string `json:"position"` // never negative
	Entry         string `json:"avg_entry_price"`
	InitialMargin string `json:"initial_margin_fraction"` // in percent
	MarginMode    *int   `json:"margin_mode"`
}

// Account reads an account. The response must be from after after, or the
// error is ErrStale: acting on an old position could repeat an order. after
// is a moment on Lighter's clock, such as the At of an earlier response, not
// on this computer's.
func (c *Client) Account(ctx context.Context, index int64, after time.Time) (Account, error) {
	var resp struct {
		Accounts []wireAccount `json:"accounts"`
	}
	// The index stays out of the errors: it leads to the account's trades.
	raw, err := c.get(ctx, "/account", url.Values{"by": {"index"}, "value": {strconv.FormatInt(index, 10)}}, &resp)
	if err != nil {
		if failed := (*url.Error)(nil); errors.As(err, &failed) {
			failed.URL = "/account"
			err = fmt.Errorf("lighter /account: %w", failed)
		}
		return Account{}, err
	}
	if err := checkFresh(raw.generatedAt, after); err != nil {
		return Account{}, fmt.Errorf("lighter: account: %w", err)
	}
	if len(resp.Accounts) != 1 || resp.Accounts[0].Index == nil || *resp.Accounts[0].Index != index {
		return Account{}, errors.New("lighter: account: the response is not for the requested account alone")
	}
	a, err := resp.Accounts[0].account()
	if err != nil {
		return Account{}, fmt.Errorf("lighter: account: %w", err)
	}
	a.At = raw.generatedAt
	return a, nil
}

// account checks and converts the response. A missing field is an error,
// never 0, which would read as flat or as no open orders.
func (w wireAccount) account() (Account, error) {
	if w.Orders == nil || w.Pending == nil || w.Mode == nil || w.Positions == nil || w.ChangedAt < 0 {
		return Account{}, errors.New("the order counts, the trading mode or the positions are missing")
	}
	if *w.Orders < 0 || *w.Pending < 0 || *w.Mode != 0 && *w.Mode != 1 {
		return Account{}, fmt.Errorf("unexpected order counts %d and %d, or trading mode %d", *w.Orders, *w.Pending, *w.Mode)
	}
	a := Account{Orders: *w.Orders, Pending: *w.Pending, Unified: *w.Mode == 1, ChangedAt: time.UnixMicro(w.ChangedAt).UTC()}
	var err error
	if a.Equity, err = parseFinite(w.Equity); err != nil {
		return Account{}, fmt.Errorf("equity: %w", err)
	}
	seen := map[int]bool{}
	for _, row := range w.Positions {
		p, err := row.position()
		if err != nil {
			return Account{}, err
		}
		if seen[p.MarketID] {
			return Account{}, fmt.Errorf("market %d has two positions", p.MarketID)
		}
		seen[p.MarketID] = true
		a.Positions = append(a.Positions, p)
	}
	return a, nil
}

func (w wirePosition) position() (Position, error) {
	if w.MarketID == nil || w.MarginMode == nil || *w.MarginMode != 0 && *w.MarginMode != 1 {
		return Position{}, errors.New("a position has no market id or no known margin mode")
	}
	fail := func(what string, err error) (Position, error) {
		return Position{}, fmt.Errorf("market %d: %s: %w", *w.MarketID, what, err)
	}
	p := Position{MarketID: *w.MarketID, Isolated: *w.MarginMode == 1}
	size, err := parseFinite(w.Size)
	if err != nil {
		return fail("position size", err)
	}
	percent, err := parseFinite(w.InitialMargin)
	if err != nil {
		return fail("initial margin", err)
	}
	if percent < 0 || percent > 100 {
		return fail("initial margin", fmt.Errorf("%v is not a percentage", percent))
	}
	p.InitialMargin = percent / 100
	if size == 0 {
		return p, nil
	}
	if size < 0 || w.Sign != 1 && w.Sign != -1 {
		return fail("position", fmt.Errorf("size %v with sign %d", size, w.Sign))
	}
	p.Size = size * float64(w.Sign)
	if p.Entry, err = parseFinite(w.Entry); err != nil {
		return fail("entry price", err)
	}
	if p.Entry <= 0 {
		return fail("entry price", fmt.Errorf("%v is not positive", p.Entry))
	}
	return p, nil
}
