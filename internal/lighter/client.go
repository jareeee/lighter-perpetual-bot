// Package lighter reads Lighter's public REST API: markets, candles,
// funding and prices. It needs no API key and never trades.
package lighter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is Lighter mainnet's public API.
const DefaultBaseURL = "https://mainnet.zklighter.elliot.ai/api/v1"

// DefaultInterval spaces requests: Lighter allows about 60 weighted
// requests per rolling minute for standard accounts, and a boundary needs
// only a handful.
const DefaultInterval = 1100 * time.Millisecond

// maxBody caps a response body; the largest expected one (500 candles) is
// well under it.
const maxBody = 8 << 20

// Client calls the public API. Its zero value is not usable; use New.
type Client struct {
	baseURL string
	http    *http.Client

	mu       sync.Mutex
	interval time.Duration
	next     time.Time // earliest time the next request may start
}

// New returns a client for baseURL. A nil httpClient means one with a
// 10-second timeout. interval is the minimum gap between requests.
func New(baseURL string, httpClient *http.Client, interval time.Duration) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), http: httpClient, interval: interval}
}

// APIError is a response that is not a success: an HTTP status other than
// 200, or a body whose "code" is not 200.
type APIError struct {
	Path    string
	Status  int
	Code    int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("lighter %s: http %d, code %d: %s", e.Path, e.Status, e.Code, e.Message)
}

// wait blocks until the rate limit allows a request, or ctx is done.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	start := c.next
	if start.Before(now) {
		start = now
	}
	c.next = start.Add(c.interval)
	c.mu.Unlock()

	t := time.NewTimer(time.Until(start))
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// get requests path with query and decodes a successful body into v. It
// returns the raw body as well, for snapshots.
func (c *Client) get(ctx context.Context, path string, query url.Values, v any) ([]byte, error) {
	if err := c.wait(ctx); err != nil {
		return nil, err
	}
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "lighter-perpetual-bot")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("lighter %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }() // the body is fully read; a close error changes nothing
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("lighter %s: read body: %w", path, err)
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("lighter %s: response larger than %d bytes", path, maxBody)
	}

	var head struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &head) // a non-JSON error page leaves code 0
	if resp.StatusCode != http.StatusOK || head.Code != http.StatusOK {
		return body, &APIError{Path: path, Status: resp.StatusCode, Code: head.Code, Message: head.Message}
	}
	if err := json.Unmarshal(body, v); err != nil {
		return body, fmt.Errorf("lighter %s: decode: %w", path, err)
	}
	return body, nil
}
