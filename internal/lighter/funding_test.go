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

func fundingRow(at time.Time, value, direction string) string {
	return fmt.Sprintf(`{"timestamp": %d, "value": %q, "rate": "0.0012", "direction": %q}`, at.Unix(), value, direction)
}

// fakeFundings serves an hourly dummy payment the way the live API does:
// both ends are exclusive and only the newest limit payments come back. See
// TestFundingsSkipsPaymentAtStart for the exception at start.
func fakeFundings(t *testing.T, limit int, requests *int) *Client {
	t.Helper()
	return serve(t, func(w http.ResponseWriter, r *http.Request) {
		*requests++
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/fundings" || q.Get("market_id") != "7" || q.Get("resolution") != "1h" || q.Get("count_back") != "0" {
			t.Errorf("unexpected request %s", r.URL)
		}
		start, _ := strconv.ParseInt(q.Get("start_timestamp"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end_timestamp"), 10, 64)
		var rows []string
		for at := time.UnixMilli(start).Truncate(time.Hour).Add(time.Hour); at.UnixMilli() < end; at = at.Add(time.Hour) {
			rows = append(rows, fundingRow(at, "0.02", "long"))
		}
		rows = rows[max(0, len(rows)-limit):]
		_, _ = fmt.Fprintf(w, `{"code": 200, "resolution": "1h", "fundings": [%s]}`, strings.Join(rows, ","))
	})
}

func TestFundings(t *testing.T) {
	tests := []struct {
		name         string
		start, end   time.Time
		wantFirst    time.Time
		want         int
		wantRequests int
	}{
		// The payment at start went to whoever held the position before.
		{"excludes start, includes end", day, day.Add(3 * time.Hour), day.Add(time.Hour), 3, 1},
		{"ends between payments", day.Add(time.Minute), day.Add(3*time.Hour + time.Minute), day.Add(time.Hour), 3, 1},
		{"one 12H hold, several pages", day, day.Add(12 * time.Hour), day.Add(time.Hour), 12, 3},
		{"no payment inside", day.Add(time.Minute), day.Add(2 * time.Minute), time.Time{}, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			got, err := fakeFundings(t, 5, &requests).Fundings(context.Background(), 7, tt.start, tt.end)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tt.want || requests != tt.wantRequests {
				t.Fatalf("got %d payments in %d requests, want %d in %d", len(got), requests, tt.want, tt.wantRequests)
			}
			for i, f := range got {
				if want := tt.wantFirst.Add(time.Duration(i) * time.Hour); !f.Time.Equal(want) || f.LongPays != 0.02 {
					t.Errorf("payment %d = %+v, want 0.02 at %v", i, f, want)
				}
			}
		})
	}
}

func fundingReply(rows string) http.HandlerFunc {
	return reply(200, `{"code": 200, "resolution": "1h", "fundings": [`+rows+`]}`)
}

func TestFundingDirection(t *testing.T) {
	c := serve(t, fundingReply(fundingRow(day.Add(time.Hour), "0.5", "long")+","+fundingRow(day.Add(2*time.Hour), "0.25", "short")))
	got, err := c.Fundings(context.Background(), 7, day, day.Add(2*time.Hour))
	if err != nil || len(got) != 2 || got[0].LongPays != 0.5 || got[1].LongPays != -0.25 {
		t.Errorf("Fundings = %+v, %v; want long paying 0.5, then -0.25", got, err)
	}
}

func TestFundingsSkipsPaymentAtStart(t *testing.T) {
	// It is not ours, so it must not count, nor fail the call.
	c := serve(t, fundingReply(fundingRow(day, "", "?")+","+fundingRow(day.Add(time.Hour), "0.02", "long")))
	got, err := c.Fundings(context.Background(), 7, day, day.Add(time.Hour))
	if err != nil || len(got) != 1 || !got[0].Time.Equal(day.Add(time.Hour)) {
		t.Errorf("Fundings = %+v, %v; want only the payment after start", got, err)
	}
}

func TestFundingsNotPublished(t *testing.T) {
	for name, rows := range map[string]string{
		"newest missing": fundingRow(day.Add(time.Hour), "0.02", "long"),
		"all missing":    "",
	} {
		_, err := serve(t, fundingReply(rows)).Fundings(context.Background(), 7, day, day.Add(2*time.Hour))
		if !errors.Is(err, ErrFundingNotPublished) {
			t.Errorf("%s: error = %v, want ErrFundingNotPublished", name, err)
		}
	}
}

func TestFundingsRejects(t *testing.T) {
	at := day.Add(time.Hour)
	ok := fundingRow(at, "0.02", "long")
	tests := []struct{ name, rows, want string }{
		{"missing time", `{"value": "0.02", "direction": "long"}`, "timestamp is missing"},
		{"time in milliseconds", strings.Replace(ok, strconv.FormatInt(at.Unix(), 10), strconv.FormatInt(at.UnixMilli(), 10), 1), "on the hour in seconds"},
		{"off the hour", fundingRow(at.Add(time.Minute), "0.02", "long"), "on the hour in seconds"},
		{"missing value", fundingRow(at, "", "long"), "not a finite number"},
		{"NaN value", fundingRow(at, "NaN", "long"), "not a finite number"},
		{"negative value", fundingRow(at, "-0.02", "short"), "is negative"},
		{"unknown direction", fundingRow(at, "0.02", "both"), "unknown direction"},
		{"duplicate", ok + "," + ok, "is not after"},
		{"after the end", fundingRow(day.Add(5*time.Hour), "0.02", "long"), "at or after the requested end"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := serve(t, fundingReply(tt.rows)).Fundings(context.Background(), 7, day, day.Add(3*time.Hour))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
	for body, want := range map[string]string{
		`{"code": 200, "resolution": "1d", "fundings": []}`: `got "1d"`,
		`{"code": 200, "resolution": "1h"}`:                 "no funding list",
	} {
		_, err := serve(t, reply(200, body)).Fundings(context.Background(), 7, day, day.Add(3*time.Hour))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("body %s: error = %v, want %q", body, err, want)
		}
	}
	if _, err := New("http://127.0.0.1:1", nil, 0).Fundings(context.Background(), 7, day, day); err == nil {
		t.Error("empty range: no error")
	}
}
