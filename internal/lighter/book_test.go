package lighter

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

const bookBody = `{"code": 200, "total_asks": 2, "asks": [
  {"price": "100.5", "remaining_base_amount": "1.5"}, {"price": "100.5", "remaining_base_amount": "2"}], "total_bids": 2, "bids": [
  {"price": "99.5", "remaining_base_amount": "3"}, {"price": "98", "remaining_base_amount": "4"}]}`

func TestBook(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/orderBookOrders" || r.URL.RawQuery != "limit=250&market_id=7" {
			t.Errorf("unexpected request %s", r.URL)
		}
		at(day, bookBody)(w, r)
	})
	got, err := c.Book(t.Context(), 7, time.Time{})
	want := Book{Asks: []Level{{100.5, 1.5}, {100.5, 2}}, Bids: []Level{{99.5, 3}, {98, 4}}, At: day}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Book = %+v, %v; want %+v", got, err, want)
	}
	if got, err := serve(t, reply(200, `{"code": 200, "asks": [], "bids": []}`)).Book(t.Context(), 7, time.Time{}); err != nil || len(got.Asks)+len(got.Bids) != 0 {
		t.Errorf("an empty book gives %+v, %v", got, err)
	}
}

func TestBookRejects(t *testing.T) {
	tests := []struct{ name, old, new, want string }{
		{"no asks", `"asks"`, `"other"`, "asks: missing"},
		{"no bids", `"bids"`, `"other"`, "bids: missing"},
		{"no price", `"price": "99.5", `, ``, "price"},
		{"no size", `, "remaining_base_amount": "3"`, ``, "size"},
		{"zero size", `"3"`, `"0"`, "an order of 0"},
		{"negative price", `"98"`, `"-98"`, "at -98"},
		{"asks not sorted", `"100.5", "remaining_base_amount": "2"`, `"100.4", "remaining_base_amount": "2"`, "not sorted"},
		{"bids not sorted", `"98"`, `"99.6"`, "not sorted"},
		{"crossed", `"99.5"`, `"100.5"`, "not below the best ask"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(bookBody, tt.old) {
				t.Fatalf("%q is not in the response", tt.old)
			}
			body := strings.Replace(bookBody, tt.old, tt.new, 1)
			_, err := serve(t, reply(200, body)).Book(t.Context(), 7, time.Time{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestBookFresh(t *testing.T) {
	c := serve(t, at(day, bookBody))
	if _, err := c.Book(t.Context(), 7, day); !errors.Is(err, ErrStale) {
		t.Errorf("error = %v, want ErrStale", err)
	}
	if _, err := c.Book(t.Context(), 7, day.Add(-cacheLife-time.Millisecond)); err != nil {
		t.Error(err)
	}
}
