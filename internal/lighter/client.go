// Package lighter is a client for Lighter's REST API: markets, candles,
// funding, prices, order books, accounts and transactions. It never sees an
// API key: what it sends was signed elsewhere.
package lighter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultBaseURL is Lighter mainnet's public API.
const DefaultBaseURL = "https://mainnet.zklighter.elliot.ai/api/v1"

// DefaultInterval spaces requests: Lighter allows about 60 weighted
// requests per rolling minute for standard accounts, and a boundary needs
// only a handful. It assumes every request weighs 1; Lighter's weight
// table did not render when this was written (docs/plans/phase-2.md).
const DefaultInterval = 1100 * time.Millisecond

// rateLimitPause is how long the client stops after an HTTP 429 without a
// usable Retry-After: Lighter's window is a rolling minute.
const rateLimitPause = time.Minute

// maxBody caps a response body; the largest expected one (500 candles) is
// well under it.
const maxBody = 8 << 20

// Client calls the API. Its zero value is not usable; use New.
type Client struct {
	baseURL string
	http    *http.Client

	reads atomic.Int64 // calls of CandleEndingAt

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

// Transient reports whether err is a failure that the same request may not
// have again a little later: no connection, a timeout, a rate limit, a server
// error or a stale response. A response that makes no sense is not transient, nor is a
// request that cannot work, such as one with a bad URL or certificate.
func Transient(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false // we gave up, not the server
	}
	if errors.Is(err, ErrStale) {
		return true
	}
	var api *APIError
	if errors.As(err, &api) {
		// The body's code can say so under HTTP 200. Lighter's own codes
		// have 5 digits.
		serverError := func(code int) bool {
			return code == http.StatusTooManyRequests || code >= 500 && code <= 599
		}
		return serverError(api.Status) || serverError(api.Code)
	}
	var timeout net.Error
	var network *net.OpError
	return errors.As(err, &timeout) && timeout.Timeout() || errors.As(err, &network) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) // cut off
}

// wait blocks until the rate limit allows a request, or ctx is done. A
// request whose ctx ends while waiting gives its slot back if no later
// request has reserved one, so cancelled calls cannot stall later ones.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	start := c.next
	if start.Before(now) {
		start = now
	}
	c.next = start.Add(c.interval)
	reserved := c.next
	c.mu.Unlock()

	t := time.NewTimer(time.Until(start))
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		if c.next.Equal(reserved) {
			c.next = start
		}
		c.mu.Unlock()
		return ctx.Err()
	}
}

// pause stops all requests for d after the server rate-limited us.
func (c *Client) pause(d time.Duration) {
	c.mu.Lock()
	if until := time.Now().Add(d); until.After(c.next) {
		c.next = until
	}
	c.mu.Unlock()
}

// response is a raw response, as get received it.
type response struct {
	body []byte
	// generatedAt is the Date header: when Lighter produced the body, by
	// its own clock and to the second below. Lighter's CDN caches responses
	// for about 10 seconds and keeps the original Date, so this can be
	// older than the request. It is zero if the header is missing.
	generatedAt time.Time
}

// get requests path with query and decodes a successful body into v.
func (c *Client) get(ctx context.Context, path string, query url.Values, v any) (response, error) {
	return c.getPrivate(ctx, "", path, query, v)
}

// getPrivate is get with an auth token, for what only the owner of the
// account may read. The token goes in a header, as a URL ends up in logs.
func (c *Client) getPrivate(ctx context.Context, token, path string, query url.Values, v any) (response, error) {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return response{}, err
	}
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	return c.do(req, v)
}

// do sends a request and decodes a successful body into v. Its errors name
// the path but not the query, which may have the index of the account: that
// leads to the account's trades.
func (c *Client) do(req *http.Request, v any) (response, error) {
	if err := c.wait(req.Context()); err != nil {
		return response{}, err
	}
	path := strings.TrimPrefix(req.URL.String(), c.baseURL)
	path, _, _ = strings.Cut(path, "?")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "lighter-perpetual-bot")
	resp, err := c.http.Do(req)
	if err != nil {
		if failed := (*url.Error)(nil); errors.As(err, &failed) {
			failed.URL = path
		}
		return response{}, fmt.Errorf("lighter %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }() // the body is fully read; a close error changes nothing
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return response{}, fmt.Errorf("lighter %s: read body: %w", path, err)
	}
	if len(body) > maxBody {
		return response{}, fmt.Errorf("lighter %s: response larger than %d bytes", path, maxBody)
	}

	r := response{body: body}
	if d, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		r.generatedAt = d.UTC()
	}

	var head struct {
		Code    *int   `json:"code"`
		Message string `json:"message"`
	}
	headErr := json.Unmarshal(body, &head) // an error page may not be JSON
	if resp.StatusCode == http.StatusTooManyRequests {
		c.pause(retryAfter(resp.Header.Get("Retry-After")))
	}
	if resp.StatusCode != http.StatusOK || (head.Code != nil && *head.Code != http.StatusOK) {
		code := 0
		if head.Code != nil {
			code = *head.Code
		}
		return r, &APIError{Path: path, Status: resp.StatusCode, Code: code, Message: head.Message}
	}
	if headErr != nil || head.Code == nil {
		return r, fmt.Errorf("lighter %s: http 200 but the body is not a JSON object with a code", path)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return r, fmt.Errorf("lighter %s: decode: %w", path, err)
	}
	return r, nil
}

// retryAfter reads a Retry-After header in seconds, falling back to
// rateLimitPause.
func retryAfter(h string) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(h)); err == nil && secs > 0 && secs <= 600 {
		return time.Duration(secs) * time.Second
	}
	return rateLimitPause
}
