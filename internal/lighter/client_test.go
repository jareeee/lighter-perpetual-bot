package lighter

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Responses here are hand-written dummies, never recorded market data.

func serve(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(srv.URL+"/api/v1/", srv.Client(), 0)
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

const marketsBody = `{"code": 200, "order_book_details": [
  {"symbol": "BTC", "market_id": 1, "market_type": "perp", "status": "active", "extra": 1},
  {"symbol": "ETH", "market_id": 7, "market_type": "perp", "status": "active"},
  {"symbol": "OLD", "market_id": 9, "market_type": "perp", "status": "inactive"}
]}`

func TestPerpMarketID(t *testing.T) {
	var gotPath, gotQuery, gotUA string
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotUA = r.URL.Path, r.URL.RawQuery, r.UserAgent()
		_, _ = w.Write([]byte(marketsBody))
	})
	id, err := c.PerpMarketID(context.Background(), "ETH")
	if err != nil || id != 7 {
		t.Fatalf("PerpMarketID = %d, %v; want 7", id, err)
	}
	if gotPath != "/api/v1/orderBookDetails" || gotQuery != "filter=perp" || gotUA != "lighter-perpetual-bot" {
		t.Errorf("request %s?%s (UA %q)", gotPath, gotQuery, gotUA)
	}
}

func TestPerpMarketIDRejects(t *testing.T) {
	dup := strings.Replace(marketsBody, `"symbol": "BTC"`, `"symbol": "ETH"`, 1)
	tests := []struct{ name, body, symbol, want string }{
		{"missing", marketsBody, "SOL", "no perp market"},
		{"inactive", marketsBody, "OLD", "not active"},
		{"duplicate", dup, "ETH", "2 perp markets"},
		{"no market_id", strings.Replace(marketsBody, `"market_id": 7, `, ``, 1), "ETH", "no market_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, reply(200, tt.body))
			if _, err := c.PerpMarketID(context.Background(), tt.symbol); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestAPIErrors(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		wantHTTP     int
		wantCode     int
		wantMessages string
	}{
		{"http error page", 502, "<html>bad gateway</html>", 502, 0, ""},
		{"code not 200", 200, `{"code": 20001, "message": "invalid param"}`, 200, 20001, "invalid param"},
		{"rate limited", 429, `{"code": 429, "message": "too many requests"}`, 429, 429, "too many requests"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := serve(t, reply(tt.status, tt.body)).Markets(context.Background())
			var ae *APIError
			if !errors.As(err, &ae) || ae.Status != tt.wantHTTP || ae.Code != tt.wantCode || ae.Message != tt.wantMessages {
				t.Errorf("error = %#v, want APIError{Status %d, Code %d}", err, tt.wantHTTP, tt.wantCode)
			}
		})
	}
}

func TestMalformedBody(t *testing.T) {
	for body, want := range map[string]string{
		`{"code": 200, "order_book_details": "nope"}`: "decode",
		`<html>maintenance</html>`:                    "not a JSON object with a code",
		`{"order_book_details": []}`:                  "not a JSON object with a code",
	} {
		_, err := serve(t, reply(200, body)).Markets(context.Background())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("body %s: error = %v, want %q", body, err, want)
		}
	}
}

func TestSymbolIsNormalised(t *testing.T) {
	if id, err := serve(t, reply(200, marketsBody)).PerpMarketID(context.Background(), " eth "); err != nil || id != 7 {
		t.Errorf("PerpMarketID = %d, %v; want 7", id, err)
	}
}

func TestRateLimitedPausesClient(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	before := time.Now()
	_, _ = c.Markets(context.Background())
	if wait := c.next.Sub(before); wait < 29*time.Second {
		t.Errorf("next request allowed after %v, want about 30s", wait)
	}
	if got := retryAfter("bogus"); got != rateLimitPause {
		t.Errorf("retryAfter(bogus) = %v, want %v", got, rateLimitPause)
	}
}

func TestCancelledWaitReturnsSlot(t *testing.T) {
	c := New("http://127.0.0.1:1", nil, time.Hour)
	c.next = time.Now().Add(time.Minute)
	reservedFrom := c.next
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	_ = c.wait(ctx)
	if !c.next.Equal(reservedFrom) {
		t.Errorf("next = %v after a cancelled wait, want it back at %v", c.next, reservedFrom)
	}
}

func TestRateLimitSpacesRequests(t *testing.T) {
	srv := httptest.NewServer(reply(200, marketsBody))
	t.Cleanup(srv.Close)
	c := New(srv.URL, srv.Client(), 50*time.Millisecond)
	start := time.Now()
	for range 3 {
		if _, err := c.Markets(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Errorf("3 requests took %v, want at least 2 intervals", elapsed)
	}
}

func TestRateLimitHonoursContext(t *testing.T) {
	c := New("http://127.0.0.1:1", nil, time.Hour)
	c.next = time.Now().Add(time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := c.Markets(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want context.DeadlineExceeded", err)
	}
}

// tlsServer is an HTTPS server whose certificate nobody trusts.
func tlsServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(reply(200, `{}`))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestTransient(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	slow := serve(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	slow.http.Timeout = 20 * time.Millisecond
	stalls := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte(`{"code"`))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	stalls.http.Timeout = 50 * time.Millisecond
	dropped := serve(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	noDisk := New("http://127.0.0.1:1", &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
		return nil, &fs.PathError{Op: "open", Path: "x", Err: fs.ErrPermission}
	})}, 0)
	tests := []struct {
		name string
		c    *Client
		ctx  context.Context
		want bool
	}{
		{"body stalls", stalls, ctx, true},
		{"connection dropped", dropped, ctx, true},
		{"server error in the body", serve(t, reply(200, `{"code": 500}`)), ctx, true},
		{"snapshot cannot be written", noDisk, ctx, false},
		{"no scheme", New("localhost:8080", nil, 0), ctx, false},
		{"unknown certificate", New(tlsServer(t), nil, 0), ctx, false},
		{"no connection", New("http://127.0.0.1:1", nil, 0), ctx, true},
		{"timeout", slow, ctx, true},
		{"rate limited", serve(t, reply(429, `{}`)), ctx, true},
		{"server error", serve(t, reply(502, `<html>`)), ctx, true},
		{"bad request", serve(t, reply(400, `{"code": 22400}`)), ctx, false},
		{"not JSON", serve(t, reply(200, `<html>`)), ctx, false},
		{"canceled by us", New("http://127.0.0.1:1", nil, 0), canceled, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.c.Markets(tt.ctx)
			if err == nil || Transient(err) != tt.want {
				t.Errorf("Transient(%v) = %v, want %v", err, !tt.want, tt.want)
			}
		})
	}
}
