package lighter

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

const accountBody = `{"code": 200, "total": 1, "accounts": [{"account_index": 42, "cross_asset_value": "1012.5",
  "total_order_count": 3, "pending_order_count": 1, "account_trading_mode": 0, "transaction_time": 1736467199000001, "positions": [
  {"market_id": 7, "sign": -1, "position": "0.5000", "avg_entry_price": "100.25", "initial_margin_fraction": "33.33", "margin_mode": 0},
  {"market_id": 9, "sign": 1, "position": "0.0000", "avg_entry_price": "0.00", "initial_margin_fraction": "0.00", "margin_mode": 1}
]}]}`

// at replies with body, produced at the given moment.
func at(date time.Time, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", date.Format(http.TimeFormat))
		_, _ = w.Write([]byte(body))
	}
}

func TestAccount(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/account" || r.URL.RawQuery != "by=index&value=42" {
			t.Errorf("unexpected request %s", r.URL)
		}
		at(day, accountBody)(w, r)
	})
	got, err := c.Account(t.Context(), 42, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	want := Account{Equity: 1012.5, Orders: 3, Pending: 1, At: day, ChangedAt: day.Add(-time.Second + time.Microsecond), Positions: []Position{
		{MarketID: 7, Size: -0.5, Entry: 100.25, InitialMargin: got.Positions[0].InitialMargin}, {MarketID: 9, Isolated: true}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Account = %+v, want %+v", got, want)
	}
	if m := got.Positions[0].InitialMargin; m < 0.33329 || m > 0.33331 {
		t.Errorf("initial margin = %v, want 0.3333", m)
	}
	if p, ok := got.In(7); !ok || p.Size != -0.5 {
		t.Errorf("In(7) = %+v, %v", p, ok)
	}
	if p, ok := got.In(8); ok || p != (Position{MarketID: 8}) {
		t.Errorf("In(8) = %+v, %v", p, ok)
	}
}

func TestAccountRejects(t *testing.T) {
	tests := []struct{ name, old, new, want string }{
		{"other account", `"account_index": 42`, `"account_index": 43`, "not for the requested account"},
		{"no index", `"account_index": 42, `, ``, "not for the requested account"},
		{"no account", accountBody, `{"code": 200, "accounts": []}`, "not for the requested account"},
		{"no equity", `"cross_asset_value": "1012.5",`, ``, "equity"},
		{"no order count", `"total_order_count": 3, `, ``, "missing"},
		{"no pending count", `"pending_order_count": 1, `, ``, "missing"},
		{"no trading mode", `"account_trading_mode": 0, `, ``, "missing"},
		{"unknown trading mode", `"account_trading_mode": 0`, `"account_trading_mode": 2`, "trading mode 2"},
		{"no positions", `"positions"`, `"other"`, "missing"},
		{"no market", `"market_id": 7, `, ``, "no market id"},
		{"no margin mode", `, "margin_mode": 0`, ``, "margin mode"},
		{"same market twice", `"market_id": 9`, `"market_id": 7`, "two positions"},
		{"no size", `"position": "0.5000", `, ``, "position size"},
		{"negative size", `"0.5000"`, `"-0.5"`, "size -0.5"},
		{"no sign", `"sign": -1, `, ``, "sign 0"},
		{"no entry", `"avg_entry_price": "100.25", `, ``, "entry price"},
		{"zero entry", `"100.25"`, `"0"`, "not positive"},
		{"margin not a percentage", `"33.33"`, `"333"`, "not a percentage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(accountBody, tt.old) {
				t.Fatalf("%q is not in the response", tt.old)
			}
			body := strings.Replace(accountBody, tt.old, tt.new, 1)
			_, err := serve(t, reply(200, body)).Account(t.Context(), 42, time.Time{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

// The error of a failed connection has the URL, and with it the index.
func TestAccountHidesTheIndex(t *testing.T) {
	_, err := New("http://127.0.0.1:1", nil, 0).Account(t.Context(), 424242, time.Time{})
	if err == nil || strings.Contains(err.Error(), "424242") || !Transient(err) {
		t.Errorf("error = %v; want a transient one without the index", err)
	}
}

// The Date of a cached response may be newer than its body.
func TestFresh(t *testing.T) {
	c := serve(t, at(day, accountBody))
	for _, tt := range []struct {
		after time.Time
		stale bool
	}{{day.Add(-cacheLife - time.Millisecond), false}, {day.Add(-cacheLife), true}, {day, true}, {day.Add(time.Second), true}, {time.Time{}, false}} {
		_, err := c.Account(t.Context(), 42, tt.after)
		if errors.Is(err, ErrStale) != tt.stale || Transient(err) != tt.stale || !tt.stale && err != nil {
			t.Errorf("after %v: error = %v, want stale %v", tt.after, err, tt.stale)
		}
	}
	undated := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Date"] = nil
		_, _ = w.Write([]byte(accountBody))
	})
	if _, err := undated.Account(t.Context(), 42, time.Time{}); err == nil || !strings.Contains(err.Error(), "no valid Date") {
		t.Errorf("error = %v, want one about the Date header", err)
	}
}
