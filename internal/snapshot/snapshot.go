// Package snapshot records raw API responses and replays them, so a past
// boundary can be evaluated again on exactly the data the bot saw.
//
// It is for public market data only. A request's query is stored as it is,
// so never record requests that carry credentials.
package snapshot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// maxBody caps a recorded body. One byte more than the API client accepts
// (8 MiB), so an oversized body still reaches it as oversized.
const maxBody = 8<<20 + 1

// Snapshot is one recorded response: one line of a snapshot file.
type Snapshot struct {
	FetchedAt time.Time `json:"fetched_at"` // local clock, when the body was complete
	// Date is the response's Date header: when the server produced the
	// body, which is earlier than FetchedAt for a cached response.
	Date   string `json:"date"`
	Path   string `json:"path"`
	Query  string `json:"query"`
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// Recorder is an http.RoundTripper that appends every response to a file
// per UTC day in a directory, <dir>/2006-01-02.jsonl.
type Recorder struct {
	dir  string
	next http.RoundTripper
	now  func() time.Time

	mu sync.Mutex // one line at a time
}

// NewRecorder records the responses of next, or of the default transport
// if next is nil. It creates dir if needed.
func NewRecorder(dir string, next http.RoundTripper) (*Recorder, error) {
	if next == nil {
		next = http.DefaultTransport
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	return &Recorder{dir: dir, next: next, now: time.Now}, nil
}

// RoundTrip sends the request and records the response before returning it.
// If recording fails the request fails: a decision must never rest on data
// that cannot be replayed. A request without a response is not recorded.
func (r *Recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	_ = resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("snapshot: read body: %w", err)
	}
	if err := r.append(Snapshot{
		FetchedAt: r.now().UTC(),
		Date:      resp.Header.Get("Date"),
		Path:      req.URL.Path,
		Query:     req.URL.RawQuery,
		Status:    resp.StatusCode,
		Body:      string(body),
	}); err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return resp, nil
}

func (r *Recorder) append(s Snapshot) (err error) {
	line, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	name := filepath.Join(r.dir, s.FetchedAt.Format(time.DateOnly)+".jsonl")
	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	return nil
}

// Read returns the snapshots of one file, in recorded order.
func Read(name string) (out []Snapshot, err error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	defer func() { _ = f.Close() }() // read only
	dec := json.NewDecoder(f)
	for {
		var s Snapshot
		if err := dec.Decode(&s); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, fmt.Errorf("snapshot: %s: entry %d: %w", name, len(out)+1, err)
		}
		out = append(out, s)
	}
}
