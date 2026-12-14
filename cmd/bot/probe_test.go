package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeSettleUsage(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want int
	}{
		{"help", []string{"--help"}, 0},
		{"unknown flag", []string{"--nope"}, 2},
		{"extra argument", []string{"now"}, 2},
		{"no boundaries", []string{"--boundaries", "0"}, 2},
		{"interval under the rate limit", []string{"--interval", "1s"}, 2},
		{"shorter than one interval", []string{"--for", "4s"}, 2},
		{"longer than a candle", []string{"--for", "4h"}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if got := run(append([]string{"probe-settle"}, tt.args...), &stdout, &stderr); got != tt.want {
				t.Errorf("exit code = %d, want %d; stderr: %s", got, tt.want, &stderr)
			}
		})
	}
}

func TestProbeSettleNeedsMarket(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"code": 200, "order_book_details": []}`))
	}))
	t.Cleanup(srv.Close)
	dir := filepath.Join(t.TempDir(), "snapshots")
	var stdout, stderr bytes.Buffer
	code := run([]string{"probe-settle", "--url", srv.URL, "--snapshots", dir}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "no perp market") {
		t.Errorf("exit code = %d, stderr %q; want 1 and no perp market", code, &stderr)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl")); len(files) != 1 {
		t.Errorf("snapshot files = %v, want the market list recorded", files)
	}
}

// A network that is down for a moment at the start must not end a
// measurement that takes a day.
func TestProbeSettleRetriesMarketLookup(t *testing.T) {
	old := marketRetry
	marketRetry = time.Millisecond
	t.Cleanup(func() { marketRetry = old })
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"code": 200, "order_book_details": []}`))
	}))
	t.Cleanup(srv.Close)
	var stdout, stderr bytes.Buffer
	code := run([]string{"probe-settle", "--url", srv.URL, "--snapshots", t.TempDir()}, &stdout, &stderr)
	if code != 1 || calls.Load() != 3 || strings.Count(stdout.String(), "trying again") != 2 {
		t.Errorf("exit code %d after %d calls, stdout %q; want 2 retries, then no market", code, calls.Load(), &stdout)
	}
}
