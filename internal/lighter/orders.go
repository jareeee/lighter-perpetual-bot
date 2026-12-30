package lighter

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Order is an order as Lighter shows it to the owner of the account.
type Order struct {
	ID       int64 // Lighter's, for Trades
	MarketID int
	Status   string  // such as "filled", or "canceled-" and a reason
	Open     bool    // it can still fill
	Filled   float64 // in the base asset
	At       time.Time
}

// Order looks up an order by the id that the bot gave it, and returns false
// if Lighter knows none. Lighter forgets a closed order after 24 hours or
// 1000 others. token is an auth token of the account; after is as for
// Account.
func (c *Client) Order(ctx context.Context, token string, account, clientOrderID int64, after time.Time) (Order, bool, error) {
	var resp struct {
		Orders []struct {
			ID       int64  `json:"order_index"`
			ClientID int64  `json:"client_order_index"`
			Account  int64  `json:"owner_account_index"`
			MarketID *int   `json:"market_index"`
			Status   string `json:"status"`
			Filled   string `json:"filled_base_amount"`
		} `json:"orders"`
	}
	raw, err := c.getPrivate(ctx, token, "/accountOrders", url.Values{"account_index": {strconv.FormatInt(account, 10)},
		"client_order_indexes": {strconv.FormatInt(clientOrderID, 10)}}, &resp)
	if err != nil {
		return Order{}, false, err
	}
	if err := checkFresh(raw.generatedAt, after); err != nil {
		return Order{}, false, fmt.Errorf("lighter: order: %w", err)
	}
	if resp.Orders == nil {
		return Order{}, false, errors.New("lighter: order: the response has no list of orders")
	}
	if len(resp.Orders) == 0 {
		return Order{At: raw.generatedAt}, false, nil
	}
	// A client order id is free again once its order is closed. The bot
	// never uses one twice, so two orders mean that something else trades.
	o := resp.Orders[0]
	if len(resp.Orders) > 1 || o.ClientID != clientOrderID || o.Account != account || o.ID <= 0 || o.MarketID == nil || o.Status == "" {
		return Order{}, false, errors.New("lighter: order: the response is not for the requested order alone, or lacks its id, market or status")
	}
	filled, err := parseFinite(o.Filled)
	if err != nil || filled < 0 {
		return Order{}, false, fmt.Errorf("lighter: order: filled size %q", o.Filled)
	}
	open := false
	switch {
	case o.Status == "open" || o.Status == "pending" || o.Status == "in-progress":
		open = true
	case o.Status == "filled" || o.Status == "canceled" || strings.HasPrefix(o.Status, "canceled-"):
	default:
		// To take it for closed could lead to a second order.
		return Order{}, false, fmt.Errorf("lighter: order: unknown status %q", o.Status)
	}
	return Order{ID: o.ID, MarketID: *o.MarketID, Status: o.Status, Open: open, Filled: filled, At: raw.generatedAt}, true, nil
}

// Trade is a part of an order that filled, seen from the account's side.
type Trade struct {
	ID          int64
	At          time.Time
	MarketID    int
	Buy         bool
	Size, Price float64
	Fee         float64 // USD, 0 for a Standard account
}

const (
	tradesPerPage = 100       // the most that Lighter allows
	maxTradePages = 10        // an order of this bot has a handful of trades
	feeUnit       = 1_000_000 // a fee of 1 is a millionth of the value
)

type wireTrade struct {
	ID         int64  `json:"trade_id"`
	At         int64  `json:"transaction_time"` // microseconds
	MarketID   *int   `json:"market_id"`
	Size       string `json:"size"`
	Price      string `json:"price"`
	AskID      int64  `json:"ask_id"`
	BidID      int64  `json:"bid_id"`
	AskAccount int64  `json:"ask_account_id"`
	BidAccount int64  `json:"bid_account_id"`
	MakerAsk   *bool  `json:"is_maker_ask"`
	TakerFee   int64  `json:"taker_fee"` // left out if it is 0
	MakerFee   int64  `json:"maker_fee"`
}

// Trades reads the trades of an order, newest first. They can appear later
// than the order's Filled, so the caller must compare the sum with it.
func (c *Client) Trades(ctx context.Context, token string, account, orderID int64, after time.Time) ([]Trade, error) {
	query := url.Values{"account_index": {strconv.FormatInt(account, 10)}, "order_index": {strconv.FormatInt(orderID, 10)},
		"sort_by": {"trade_id"}, "limit": {strconv.Itoa(tradesPerPage)}}
	var trades []Trade
	for range maxTradePages {
		var resp struct {
			Trades []wireTrade `json:"trades"`
			Next   string      `json:"next_cursor"`
		}
		raw, err := c.getPrivate(ctx, token, "/trades", query, &resp)
		if err != nil {
			return nil, err
		}
		if err := checkFresh(raw.generatedAt, after); err != nil {
			return nil, fmt.Errorf("lighter: trades: %w", err)
		}
		if resp.Trades == nil {
			return nil, errors.New("lighter: trades: the response has no list of trades")
		}
		for _, w := range resp.Trades {
			t, err := w.trade(account, orderID)
			if err != nil {
				return nil, fmt.Errorf("lighter: trades: %w", err)
			}
			trades = append(trades, t)
		}
		if resp.Next == "" || len(resp.Trades) < tradesPerPage {
			return trades, nil
		}
		query.Set("cursor", resp.Next)
	}
	return nil, fmt.Errorf("lighter: trades: the order has more than %d", maxTradePages*tradesPerPage)
}

func (w wireTrade) trade(account, orderID int64) (Trade, error) {
	sells, buys := w.AskID == orderID && w.AskAccount == account, w.BidID == orderID && w.BidAccount == account
	if sells == buys {
		return Trade{}, errors.New("a trade is not of the requested order")
	}
	if w.ID <= 0 || w.At <= 0 || w.MarketID == nil || w.MakerAsk == nil {
		return Trade{}, errors.New("a trade lacks its id, time, market or maker side")
	}
	size, err := parseFinite(w.Size)
	if err != nil || size <= 0 {
		return Trade{}, fmt.Errorf("size %q", w.Size)
	}
	price, err := parseFinite(w.Price)
	if err != nil || price <= 0 {
		return Trade{}, fmt.Errorf("price %q", w.Price)
	}
	fee := w.TakerFee
	if *w.MakerAsk == sells {
		fee = w.MakerFee
	}
	value := size * price * float64(fee) / feeUnit
	if math.IsInf(value, 0) {
		return Trade{}, errors.New("the value is too large")
	}
	return Trade{ID: w.ID, At: time.UnixMicro(w.At).UTC(), MarketID: *w.MarketID, Buy: buys, Size: size, Price: price, Fee: value}, nil
}
