package lighter

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	orderBody = `{"code": 200, "orders": [{"order_index": 900, "client_order_index": 71, "owner_account_index": 42, "market_index": 7,
  "status": "canceled-too-much-slippage", "filled_base_amount": "0.50"}]}`
	// The account sells as the taker, then buys as the maker.
	tradesBody = `{"code": 200, "trades": [
  {"trade_id": 12, "transaction_time": 1736467200000001, "market_id": 7, "size": "0.2", "price": "100", "ask_id": 900, "bid_id": 5,
   "ask_account_id": 42, "bid_account_id": 43, "is_maker_ask": false, "taker_fee": 100, "maker_fee": 50},
  {"trade_id": 11, "transaction_time": 1736467200000000, "market_id": 7, "size": "0.3", "price": "100.5", "ask_id": 6, "bid_id": 900,
   "ask_account_id": 43, "bid_account_id": 42, "is_maker_ask": false, "taker_fee": 100}
]}`
)

// private checks the request and that the token is in its header only.
func private(t *testing.T, path, query string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1"+path || r.URL.RawQuery != query || r.Header.Get("Authorization") != "dummy-token" {
			t.Errorf("unexpected request %s with the token %q", r.URL, r.Header.Get("Authorization"))
		}
		next(w, r)
	}
}

func TestOrder(t *testing.T) {
	const query = "account_index=42&client_order_indexes=71"
	order := Order{ID: 900, MarketID: 7, Status: "canceled-too-much-slippage", Filled: 0.5, At: day}
	open := order
	open.Status, open.Open = "open", true
	tests := []struct {
		name, old, new string
		want           Order
		found          bool
		err            string
	}{
		{"closed", "", "", order, true, ""},
		{"open", "canceled-too-much-slippage", "open", open, true, ""},
		{"unknown status", "canceled-too-much-slippage", "dummy", Order{}, false, `unknown status "dummy"`},
		{"none", orderBody, `{"code": 200, "orders": []}`, Order{At: day}, false, ""},
		{"no list", orderBody, `{"code": 200}`, Order{}, false, "no list"},
		{"another order", `"client_order_index": 71`, `"client_order_index": 72`, Order{}, false, "not for the requested order"},
		{"another account", `: 42`, `: 43`, Order{}, false, "not for the requested order"},
		{"two orders", `"orders": [`, `"orders": [{"client_order_index": 71}, `, Order{}, false, "not for the requested order"},
		{"no market", `"market_index": 7,`, ``, Order{}, false, "lacks"},
		{"no filled size", `"filled_base_amount": "0.50"`, `"x": 1`, Order{}, false, "filled size"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, private(t, "/accountOrders", query, at(day, strings.Replace(orderBody, tt.old, tt.new, 1))))
			got, found, err := c.Order(t.Context(), "dummy-token", 42, 71, day.Add(-time.Minute))
			if got != tt.want || found != tt.found || (err == nil) != (tt.err == "") || err != nil && !strings.Contains(err.Error(), tt.err) {
				t.Errorf("Order = %+v, %v, %v; want %+v, %v and an error with %q", got, found, err, tt.want, tt.found, tt.err)
			}
			if _, _, err := c.Order(t.Context(), "dummy-token", 42, 71, day); tt.err == "" && !errors.Is(err, ErrStale) {
				t.Errorf("error = %v, want ErrStale", err)
			}
		})
	}
}

func TestTrades(t *testing.T) {
	const query = "account_index=42&limit=100&order_index=900&sort_by=trade_id"
	c := serve(t, private(t, "/trades", query, at(day, tradesBody)))
	got, err := c.Trades(t.Context(), "dummy-token", 42, 900, day.Add(-time.Minute))
	want := []Trade{
		{ID: 12, At: day.Add(time.Microsecond), MarketID: 7, Size: 0.2, Price: 100, Fee: 0.002},
		{ID: 11, At: day, MarketID: 7, Buy: true, Size: 0.3, Price: 100.5}, // no maker fee
	}
	if len(got) == 2 && math.Abs(got[0].Fee-0.002) < 1e-12 {
		got[0].Fee = 0.002
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Trades = %+v, %v; want %+v", got, err, want)
	}
	if _, err := c.Trades(t.Context(), "dummy-token", 42, 900, day); !errors.Is(err, ErrStale) {
		t.Errorf("error = %v, want ErrStale", err)
	}
	for _, tt := range []struct{ name, old, new, want string }{
		{"no list", tradesBody, `{"code": 200}`, "no list"},
		{"another order", `"ask_id": 900`, `"ask_id": 901`, "not of the requested order"},
		{"another account", `"ask_account_id": 42`, `"ask_account_id": 41`, "not of the requested order"},
		{"no maker side", `"is_maker_ask": false, `, ``, "lacks"},
		{"no time", `"transaction_time": 1736467200000001, `, ``, "lacks"},
		{"no size", `"size": "0.2"`, `"size": "0"`, "size"},
		{"no price", `"price": "100"`, `"price": ""`, "price"},
	} {
		c := serve(t, at(day, strings.Replace(tradesBody, tt.old, tt.new, 1)))
		if _, err := c.Trades(t.Context(), "dummy-token", 42, 900, time.Time{}); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error = %v, want one with %q", tt.name, err, tt.want)
		}
	}
}

func TestTradesPages(t *testing.T) {
	pages := 3
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		page := 0
		_, _ = fmt.Sscanf(r.URL.Query().Get("cursor"), "p%d", &page)
		rows := tradesPerPage
		if page == pages-1 {
			rows = 1
		}
		var list []string
		for i := range rows {
			list = append(list, fmt.Sprintf(`{"trade_id": %d, "transaction_time": 1, "market_id": 7, "size": "1", "price": "1", "ask_id": 900,
				"ask_account_id": 42, "is_maker_ask": true}`, 10_000-page*tradesPerPage-i))
		}
		at(day, fmt.Sprintf(`{"code": 200, "next_cursor": "p%d", "trades": [%s]}`, page+1, strings.Join(list, ",")))(w, r)
	})
	got, err := c.Trades(t.Context(), "", 42, 900, time.Time{})
	if err != nil || len(got) != 201 || got[200].ID != 9800 {
		t.Errorf("%d trades, %v; want 201 down to id 9800", len(got), err)
	}
	pages = 99
	if _, err := c.Trades(t.Context(), "", 42, 900, time.Time{}); err == nil {
		t.Error("no error for an order with too many trades")
	}
}
