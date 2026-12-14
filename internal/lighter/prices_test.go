package lighter

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

const pricesBody = `{"code": 200, "order_book_details": [
  {"symbol": "ETH", "market_id": 7, "status": "active", "mark_price": "100.5", "index_price": "101.25", "last_trade_price": 99.75}
], "spot_order_book_details": []}`

func TestPrices(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/orderBookDetails" || r.URL.RawQuery != "market_id=7" {
			t.Errorf("unexpected request %s", r.URL)
		}
		w.Header().Set("Date", day.Format(http.TimeFormat))
		_, _ = w.Write([]byte(pricesBody))
	})
	got, err := c.Prices(context.Background(), 7)
	if want := (Prices{Mark: 100.5, Index: 101.25, Last: 99.75, At: day}); err != nil || got != want {
		t.Errorf("Prices = %+v, %v; want %+v", got, err, want)
	}
}

func TestPricesRejects(t *testing.T) {
	tests := []struct{ name, old, new, want string }{
		{"other market", `"market_id": 7`, `"market_id": 8`, "not for perp market 7"},
		{"no market id", `"market_id": 7, `, ``, "not for perp market 7"},
		{"no market", pricesBody, `{"code": 200, "order_book_details": []}`, "not for perp market 7"},
		{"inactive", `"active"`, `"inactive"`, "not active"},
		{"no status", `"status": "active", `, ``, "not active"},
		{"no mark", `"mark_price": "100.5", `, ``, "mark price"},
		{"mark not a number", `"100.5"`, `"NaN"`, "mark price"},
		{"no index", `"index_price": "101.25", `, ``, "index price"},
		{"no last", `, "last_trade_price": 99.75`, ``, "last trade price is missing"},
		{"zero mark", `"100.5"`, `"0"`, "must be positive"},
		{"negative index", `"101.25"`, `"-1"`, "must be positive"},
		{"zero last", `99.75`, `0`, "must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(pricesBody, tt.old) {
				t.Fatalf("%q is not in the response", tt.old)
			}
			body := strings.Replace(pricesBody, tt.old, tt.new, 1)
			_, err := serve(t, reply(200, body)).Prices(context.Background(), 7)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestPricesNeedsDate(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Date"] = nil
		_, _ = w.Write([]byte(pricesBody))
	})
	if _, err := c.Prices(context.Background(), 7); err == nil || !strings.Contains(err.Error(), "no valid Date") {
		t.Errorf("error = %v, want one about the Date header", err)
	}
}
