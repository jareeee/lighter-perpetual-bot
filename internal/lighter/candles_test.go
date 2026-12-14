package lighter

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

var day = time.Date(2025, 1, 10, 0, 0, 0, 0, time.UTC)

const h4 = 4 * time.Hour

// fakeCandles serves dummy 4h candles the way the live API does: start is
// rounded up to the grid, an empty range is an error, end is exclusive, and
// only the newest limit candles of the range come back. It has no candles
// before first, and dates its responses generated.
func fakeCandles(t *testing.T, first, generated time.Time, limit int, requests *int) *Client {
	t.Helper()
	return serve(t, func(w http.ResponseWriter, r *http.Request) {
		*requests++
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/candles" || q.Get("market_id") != "7" || q.Get("resolution") != "4h" || q.Get("count_back") != "0" {
			t.Errorf("unexpected request %s", r.URL)
		}
		start, _ := strconv.ParseInt(q.Get("start_timestamp"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end_timestamp"), 10, 64)
		step := h4.Milliseconds()
		if start = (start + step - 1) / step * step; start >= end {
			http.Error(w, `{"code": 22400, "message": "invalid timestamps"}`, http.StatusBadRequest)
			return
		}
		var rows []string
		for ts := max(start, first.UnixMilli()); ts < end; ts += step {
			rows = append(rows, row(ts))
		}
		rows = rows[max(0, len(rows)-limit):]
		w.Header().Set("Date", generated.Format(http.TimeFormat))
		_, _ = fmt.Fprintf(w, `{"code": 200, "r": "4h", "c": [%s]}`, strings.Join(rows, ","))
	})
}

var later = day.AddDate(1, 0, 0)

func row(ms int64) string {
	return fmt.Sprintf(`{"t": %d, "o": 100, "h": 120, "l": 90, "c": 110, "v": 2, "V": 220, "i": 5}`, ms)
}

func TestCandles(t *testing.T) {
	long := day.AddDate(-1, 0, 0)
	tests := []struct {
		name         string
		first        time.Time // the market's first candle
		start, end   time.Time
		generated    time.Time // when the server produced its responses
		wantFirst    time.Time
		want         int
		wantRequests int
	}{
		{"one page", long, day, day.Add(3 * h4), time.Time{}, day, 3, 1},
		{"several pages", long, day, day.Add(12 * h4), time.Time{}, day, 12, 3},
		{"start between candles", long, day.Add(time.Hour), day.Add(3 * h4), time.Time{}, day.Add(h4), 2, 1},
		{"several pages, start between candles", long, day.Add(time.Hour), day.Add(12 * h4), time.Time{}, day.Add(h4), 11, 3},
		{"no whole candle fits", long, day.Add(time.Hour), day.Add(h4 + time.Hour), time.Time{}, time.Time{}, 0, 0},
		{"end between candles", long, day, day.Add(2*h4 + time.Hour), time.Time{}, day, 2, 1},
		{"last candle in progress", long, day, day.Add(3 * h4), day.Add(3*h4 - time.Second), day, 2, 1},
		{"last candle just closed", long, day, day.Add(3 * h4), day.Add(3 * h4), day, 3, 1},
		{"history starts later", day.Add(h4), day, day.Add(3 * h4), time.Time{}, day.Add(h4), 2, 2},
		{"history starts much later", day.Add(9 * h4), day, day.Add(12 * h4), time.Time{}, day.Add(9 * h4), 3, 3},
		{"no candles", day.Add(9 * h4), day, day.Add(3 * h4), time.Time{}, time.Time{}, 0, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			if tt.generated.IsZero() {
				tt.generated = later
			}
			c := fakeCandles(t, tt.first, tt.generated, 5, &requests)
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
	got, err := fakeCandles(t, day, later, 5, &requests).Candles(context.Background(), 7, Resolution4h, day, day.Add(h4))
	want := Candle{OpenTime: day, Open: 100, High: 120, Low: 90, Close: 110, BaseVolume: 2, QuoteVolume: 220, LastTradeID: 5}
	if err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("Candles = %+v, %v; want %+v", got, err, want)
	}
}

// The CDN ignores start, so it can answer with the cached response to an
// earlier request that had the same end.
func TestCandlesWithCachedResponses(t *testing.T) {
	ms := func(i int) int64 { return day.Add(time.Duration(i) * h4).UnixMilli() }
	tests := []struct {
		name, newest string
		want         int
	}{
		{"cached response is shorter", row(ms(2)), 3},
		{"cached response is longer", row(ms(-1)) + "," + row(ms(0)) + "," + row(ms(1)) + "," + row(ms(2)), 3},
		// The newest candle is missing, the older ones must not be.
		{"cached response is empty", "", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, func(w http.ResponseWriter, r *http.Request) {
				rows := tt.newest
				if r.URL.Query().Get("end_timestamp") != strconv.FormatInt(ms(3), 10) {
					rows = row(ms(0)) + "," + row(ms(1))
				}
				_, _ = fmt.Fprintf(w, `{"code": 200, "r": "4h", "c": [%s]}`, rows)
			})
			got, err := c.Candles(context.Background(), 7, Resolution4h, day, day.Add(3*h4))
			if err != nil || len(got) != tt.want || !got[0].OpenTime.Equal(day) {
				t.Errorf("Candles = %+v, %v; want the %d candles from %v", got, err, tt.want, day)
			}
		})
	}
}

func TestCandlesNeedsCandleList(t *testing.T) {
	for _, body := range []string{`{"code": 200, "r": "4h"}`, `{"code": 200, "r": "4h", "c": null}`} {
		_, err := serve(t, reply(200, body)).Candles(context.Background(), 7, Resolution4h, day, day.Add(h4))
		if err == nil || !strings.Contains(err.Error(), "no candle list") {
			t.Errorf("body %s: error = %v, want one about the candle list", body, err)
		}
	}
}

// A candle that has just opened may have no valid prices yet. It is left out
// anyway, so it must not fail the call.
func TestCandlesSkipsUnwantedBeforeValidating(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", day.Add(h4+time.Second).Format(http.TimeFormat))
		_, _ = fmt.Fprintf(w, `{"code": 200, "r": "4h", "c": [%s, {"t": %d, "o": 0}]}`, row(day.UnixMilli()), day.Add(h4).UnixMilli())
	})
	got, err := c.Candles(context.Background(), 7, Resolution4h, day, day.Add(2*h4))
	if err != nil || len(got) != 1 {
		t.Errorf("Candles = %+v, %v; want only the closed candle", got, err)
	}
}

func TestCandlesNeedsDate(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Date"] = nil
		_, _ = fmt.Fprintf(w, `{"code": 200, "r": "4h", "c": [%s]}`, row(day.UnixMilli()))
	})
	_, err := c.Candles(context.Background(), 7, Resolution4h, day, day.Add(h4))
	if err == nil || !strings.Contains(err.Error(), "no valid Date header") {
		t.Errorf("error = %v, want one about the Date header", err)
	}
}

func TestCandlesIgnoresRawPrices(t *testing.T) {
	requests := 0
	want, _ := fakeCandles(t, day, later, 5, &requests).Candles(context.Background(), 7, Resolution4h, day, day.Add(h4))
	raw := strings.Replace(row(day.UnixMilli()), `"i": 5`, `"i": 5, "O": 101, "H": 119, "L": 91, "C": 111`, 1)
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", later.Format(http.TimeFormat))
		_, _ = fmt.Fprintf(w, `{"code": 200, "r": "4h", "c": [%s]}`, raw)
	})
	got, err := c.Candles(context.Background(), 7, Resolution4h, day, day.Add(h4))
	if err != nil || len(got) != 1 || len(want) != 1 || got[0] != want[0] {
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

func TestCandleEndingAt(t *testing.T) {
	ends := map[string]bool{}
	requests := 0
	c := fakeCandles(t, day.AddDate(0, 0, -1), day.Add(h4+time.Second), 5, &requests)
	c.http.Transport = roundTripper(func(r *http.Request) (*http.Response, error) {
		ends[r.URL.Query().Get("end_timestamp")] = true
		return http.DefaultTransport.RoundTrip(r)
	})
	for range 3 {
		got, at, err := c.CandleEndingAt(context.Background(), 7, Resolution4h, day.Add(h4))
		if err != nil || !got.OpenTime.Equal(day) || !at.Equal(day.Add(h4+time.Second)) {
			t.Fatalf("CandleEndingAt = %+v, %v, %v", got, at, err)
		}
	}
	if len(ends) != 3 {
		t.Errorf("3 reads used the ends %v, want 3 different ones to miss the cache", ends)
	}
	// It ends after the response was produced, so it is still moving.
	if _, _, err := c.CandleEndingAt(context.Background(), 7, Resolution4h, day.Add(2*h4)); !errors.Is(err, ErrNoCandle) {
		t.Errorf("open candle: error = %v, want ErrNoCandle", err)
	}
	if _, _, err := c.CandleEndingAt(context.Background(), 7, Resolution4h, day.Add(time.Hour)); err == nil {
		t.Error("end off the grid: no error")
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
