package lighter

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

var day = time.Date(2030, 1, 10, 0, 0, 0, 0, time.UTC)

const h4 = 4 * time.Hour

// fakeCandles serves dummy 4h candles the way the live API does: start is
// rounded down to the grid, end is exclusive, and only the newest limit
// candles of the range come back. It has no candles before first.
func fakeCandles(t *testing.T, first time.Time, limit int, requests *int) *Client {
	t.Helper()
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		*requests++
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/candles" || q.Get("market_id") != "7" || q.Get("resolution") != "4h" || q.Get("count_back") != "0" {
			t.Errorf("unexpected request %s", r.URL)
		}
		start, _ := strconv.ParseInt(q.Get("start_timestamp"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end_timestamp"), 10, 64)
		step := h4.Milliseconds()
		var rows []string
		for ts := max(start-start%step, first.UnixMilli()); ts < end; ts += step {
			rows = append(rows, row(ts))
		}
		rows = rows[max(0, len(rows)-limit):]
		_, _ = fmt.Fprintf(w, `{"code": 200, "r": "4h", "c": [%s]}`, strings.Join(rows, ","))
	})
	c.now = func() time.Time { return day.AddDate(1, 0, 0) }
	return c
}

func row(ms int64) string {
	return fmt.Sprintf(`{"t": %d, "o": 100, "h": 120, "l": 90, "c": 110, "v": 2, "V": 220, "i": 5}`, ms)
}

func TestCandles(t *testing.T) {
	long := day.AddDate(-1, 0, 0)
	tests := []struct {
		name         string
		first        time.Time // the market's first candle
		start, end   time.Time
		now          time.Time
		wantFirst    time.Time
		want         int
		wantRequests int
	}{
		{"one page", long, day, day.Add(3 * h4), time.Time{}, day, 3, 1},
		{"several pages", long, day, day.Add(12 * h4), time.Time{}, day, 12, 3},
		{"start between candles", long, day.Add(time.Hour), day.Add(3 * h4), time.Time{}, day.Add(h4), 2, 1},
		{"end between candles", long, day, day.Add(2*h4 + time.Hour), time.Time{}, day, 2, 1},
		{"last candle in progress", long, day, day.Add(3 * h4), day.Add(3*h4 - time.Second), day, 2, 1},
		{"last candle just closed", long, day, day.Add(3 * h4), day.Add(3 * h4), day, 3, 1},
		{"history starts later", day.Add(h4), day, day.Add(3 * h4), time.Time{}, day.Add(h4), 2, 2},
		{"no candles", day.Add(9 * h4), day, day.Add(3 * h4), time.Time{}, time.Time{}, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			c := fakeCandles(t, tt.first, 5, &requests)
			if !tt.now.IsZero() {
				c.now = func() time.Time { return tt.now }
			}
			got, err := c.Candles(context.Background(), 7, Resolution4h, tt.start, tt.end)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tt.want || requests != tt.wantRequests {
				t.Fatalf("got %d candles in %d requests, want %d in %d", len(got), requests, tt.want, tt.wantRequests)
			}
			for i, k := range got {
				if want := tt.wantFirst.Add(time.Duration(i) * h4); !k.OpenTime.Equal(want) {
					t.Errorf("candle %d opens at %v, want %v", i, k.OpenTime, want)
				}
			}
		})
	}
}

func TestCandleFields(t *testing.T) {
	requests := 0
	got, err := fakeCandles(t, day, 5, &requests).Candles(context.Background(), 7, Resolution4h, day, day.Add(h4))
	want := Candle{OpenTime: day, Open: 100, High: 120, Low: 90, Close: 110, BaseVolume: 2, QuoteVolume: 220, LastTradeID: 5}
	if err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("Candles = %+v, %v; want %+v", got, err, want)
	}
}

func TestCandlesRejectsBadResponses(t *testing.T) {
	ms := day.UnixMilli()
	ok := row(ms)
	tests := []struct{ name, res, rows, want string }{
		{"other resolution", "1h", ok, `got "1h"`},
		{"missing close", "4h", strings.Replace(ok, `"c": 110, `, ``, 1), "field is missing"},
		{"missing trade id", "4h", strings.Replace(ok, `, "i": 5`, ``, 1), "field is missing"},
		{"null price", "4h", strings.Replace(ok, `"o": 100`, `"o": null`, 1), "field is missing"},
		{"timestamp in seconds", "4h", row(day.Unix()), "grid in milliseconds"},
		{"off the grid", "4h", row(ms + 1), "grid in milliseconds"},
		{"zero low", "4h", strings.Replace(ok, `"l": 90`, `"l": 0`, 1), "inconsistent"},
		{"low above close", "4h", strings.Replace(ok, `"l": 90`, `"l": 115`, 1), "inconsistent"},
		{"high below close", "4h", strings.Replace(ok, `"h": 120`, `"h": 105`, 1), "inconsistent"},
		{"negative volume", "4h", strings.Replace(ok, `"v": 2`, `"v": -2`, 1), "negative volume"},
		{"duplicate", "4h", ok + "," + ok, "does not open after"},
		{"descending", "4h", row(ms+h4.Milliseconds()) + "," + ok, "does not open after"},
		{"after the end", "4h", row(ms + 3*h4.Milliseconds()), "at or after the requested end"},
		{"price overflow", "4h", strings.Replace(ok, `"h": 120`, `"h": 1e400`, 1), "decode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, reply(200, fmt.Sprintf(`{"code": 200, "r": %q, "c": [%s]}`, tt.res, tt.rows)))
			_, err := c.Candles(context.Background(), 7, Resolution4h, day, day.Add(3*h4))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestCandlesRejectsBadArguments(t *testing.T) {
	c := New("http://127.0.0.1:1", nil, 0)
	if _, err := c.Candles(context.Background(), 7, Resolution4h, day, day); err == nil || !strings.Contains(err.Error(), "start must be before end") {
		t.Errorf("empty range: error = %v", err)
	}
	if _, err := c.Candles(context.Background(), 7, Resolution{}, day, day.Add(h4)); err == nil || !strings.Contains(err.Error(), "no resolution") {
		t.Errorf("zero resolution: error = %v", err)
	}
}
