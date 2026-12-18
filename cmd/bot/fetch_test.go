package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/candles"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
)

const h4 = 4 * time.Hour

// fakeLighter serves an ETH market and dummy 4h candles without the ones in
// missing. Every response is dated a second after the one before. The
// requests in broken, counted from 1, get a page that is not JSON.
func fakeLighter(t *testing.T, broken []int, missing ...time.Time) string {
	t.Helper()
	requests := 0 // the client sends one at a time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Date", time.Now().Add(time.Duration(requests)*time.Second).UTC().Format(http.TimeFormat))
		if r.URL.Path == "/orderBookDetails" {
			_, _ = w.Write([]byte(`{"code": 200, "order_book_details": [{"symbol": "ETH", "market_id": 7, "market_type": "perp", "status": "active"}]}`))
			return
		}
		if slices.Contains(broken, requests) {
			_, _ = w.Write([]byte("<html>"))
			return
		}
		q := r.URL.Query()
		if q.Get("market_id") != "7" {
			t.Errorf("unexpected request %s", r.URL)
		}
		start, _ := strconv.ParseInt(q.Get("start_timestamp"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end_timestamp"), 10, 64)
		var rows []string
		for ; start < end; start += h4.Milliseconds() {
			if !slices.ContainsFunc(missing, time.UnixMilli(start).Equal) {
				rows = append(rows, fmt.Sprintf(`{"t": %d, "o": 100, "h": 120, "l": 90, "c": 110, "v": 2, "V": 220, "i": 5}`, start))
			}
		}
		_, _ = fmt.Fprintf(w, `{"code": 200, "r": "4h", "c": [%s]}`, strings.Join(rows, ","))
	}))
	t.Cleanup(srv.Close)
	old := requestInterval
	requestInterval = 0
	t.Cleanup(func() { requestInterval = old })
	return srv.URL
}

func TestFetch(t *testing.T) {
	// The example strategy opens its candles at 16:00 and needs 6 of them.
	boundary := candles.WindowOpen(time.Now(), 16)
	tests := []struct {
		name    string
		broken  []int
		missing []time.Time
		limit   string
		want    int
		summary string // the end of stdout
		stderr  string
	}{
		{"complete", nil, nil, "1m", 0, "12H candles 160/160  inputs ok\n", ""},
		{"settle read fails", []int{2}, nil, "1m", 0, "12H candles 160/160  inputs ok\n", ""},
		{"history read fails", []int{4}, nil, "1m", 0, "12H candles 160/160  inputs ok\n", ""},
		{"gap", nil, []time.Time{boundary.Add(-5 * h4)}, "1m", 1, "12H candles 159/160  inputs gap\n", "gap: "},
		{"gap before the strategy's history", nil, []time.Time{boundary.Add(-20 * h4)}, "1m", 0, "12H candles 159/160  inputs ok\n", ""},
		{"newest candle missing", nil, []time.Time{boundary.Add(-h4)}, "2s", 1, "", "did not settle in time"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url, dir := fakeLighter(t, tt.broken, tt.missing...), t.TempDir()
			var stdout, stderr bytes.Buffer
			code := run([]string{"fetch", "--strategy", mainStrategy, "--url", url, "--snapshots", dir,
				"--delay", "0s", "--retry", "10ms", "--limit", tt.limit}, &stdout, &stderr)
			if code != tt.want || !strings.HasSuffix(stdout.String(), tt.summary) || !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("exit code %d, want %d\nstdout: %s\nstderr: %s", code, tt.want, &stdout, &stderr)
			}
			if files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl")); len(files) == 0 {
				t.Error("no responses were recorded")
			}
		})
	}
}

// The error must say why, not only that time ran out.
func TestFetchUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)
	var stdout, stderr bytes.Buffer
	code := run([]string{"fetch", "--strategy", mainStrategy, "--url", srv.URL, "--snapshots", t.TempDir(),
		"--delay", "0s", "--retry", "50ms", "--limit", "200ms"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "the limit passed") || !strings.Contains(stderr.String(), "502") {
		t.Errorf("exit code %d, stderr %q; want 1, the limit and the 502", code, &stderr)
	}
}

func TestFetchUsage(t *testing.T) {
	t.Setenv("STRATEGY_PATH", "")
	offGrid := strings.NewReplacer(`"candle_start_hour_utc": 16`, `"candle_start_hour_utc": 17`, `[4, 16]`, `[5, 17]`).Replace(read(t, mainStrategy))
	long := strings.Replace(read(t, mainStrategy), `"min_history_candles": 6`, `"min_history_candles": 161`, 1)
	readOnly := t.TempDir()
	if err := os.Chmod(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		args   []string
		want   int
		stderr string
	}{
		{"help", []string{"--help"}, 0, "(default 5s)"},
		{"extra argument", []string{"now"}, 2, "unexpected argument"},
		{"no strategy", []string{"--delay", "1s"}, 2, "STRATEGY_PATH"},
		{"negative delay", []string{"--strategy", mainStrategy, "--delay", "-1s"}, 2, "delay >= 0"},
		{"limit too short", []string{"--strategy", mainStrategy, "--delay", "1s", "--limit", "5s"}, 2, "limit"},
		{"no such file", []string{"--strategy", "/nope.json", "--delay", "1s"}, 2, "no such file"},
		{"invalid strategy", []string{"--strategy", writeTemp(t, "s.json", "{}"), "--delay", "1s"}, 1, "invalid_strategy"},
		{"start hour off the 4h grid", []string{"--strategy", writeTemp(t, "s.json", offGrid), "--delay", "1s"}, 1, "cannot be built"},
		{"history too long", []string{"--strategy", writeTemp(t, "s.json", long), "--delay", "1s"}, 1, "more than the 160 candles"},
		{"snapshots not writable", []string{"--strategy", mainStrategy, "--delay", "1s", "--snapshots", readOnly}, 2, "permission denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := append([]string{"fetch", "--snapshots", t.TempDir()}, tt.args...)
			if got := run(args, &stdout, &stderr); got != tt.want || !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("exit code = %d, want %d; stderr: %s", got, tt.want, &stderr)
			}
		})
	}
}

func TestTarget(t *testing.T) {
	now := time.Date(2025, 1, 10, 9, 30, 0, 0, time.UTC)
	rule := settle.Rule{Retry: time.Second, Limit: 15 * time.Minute}
	past := time.Date(2025, 1, 10, 4, 0, 0, 0, time.UTC)
	if b, r := target(now, 16, false, rule); !b.Equal(past) || !b.Add(r.Limit).Equal(now.Add(rule.Limit)) {
		t.Errorf("newest boundary %v, limit %v; want %v and 15 minutes from now", b, r.Limit, past)
	}
	if b, r := target(now, 16, true, rule); !b.Equal(past.Add(12*time.Hour)) || r != rule {
		t.Errorf("next boundary %v, rule %v; want 12 hours later and the same rule", b, r)
	}
}
