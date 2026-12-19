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
	"unicode/utf8"
)

// maxBody caps a recorded body. One byte more than the API client accepts
// (8 MiB), so an oversized body still reaches it as oversized.
const maxBody = 8<<20 + 1

// recordedHeaders are the response headers worth keeping. Date says when the
// server produced the body, which is before FetchedAt for a cached response.
// Retry-After and Location change what a client does next. Age and X-Cache
// tell whether the response came from a cache.
var recordedHeaders = []string{"Date", "Retry-After", "Location", "Age", "X-Cache"}

// Snapshot is one recorded response: one line of a snapshot file.
type Snapshot struct {
	FetchedAt time.Time         `json:"fetched_at"` // local clock, when the body was complete
	Path      string            `json:"path"`
	Query     string            `json:"query"`
	Status    int               `json:"status"`
	Header    map[string]string `json:"header"` // see recordedHeaders
	Body      string            `json:"body"`
	// RawBody replaces Body if it is not valid UTF-8, which a JSON string
	// cannot hold. It is written as base64.
	RawBody []byte `json:"raw_body,omitempty"`
}

// Recorder is an http.RoundTripper that appends every response to a file
// per UTC day in a directory, <dir>/2006-01-02.jsonl.
type Recorder struct {
	dir  string
	next http.RoundTripper
	// Now gives each snapshot its FetchedAt. It is time.Now unless changed
	// before the first request.
	Now func() time.Time

	mu sync.Mutex // one line at a time
}

// NewRecorder records the responses of next, or of the default transport
// if next is nil. It creates dir if needed, and checks that it can write
// there.
func NewRecorder(dir string, next http.RoundTripper) (*Recorder, error) {
	if next == nil {
		next = http.DefaultTransport
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	f, err := os.CreateTemp(dir, ".writable-*")
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	if err := errors.Join(f.Close(), os.Remove(f.Name())); err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	return &Recorder{dir: dir, next: next, Now: time.Now}, nil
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
	s := Snapshot{
		FetchedAt: r.Now().UTC(),
		Path:      req.URL.Path,
		Query:     req.URL.RawQuery,
		Status:    resp.StatusCode,
		Header:    make(map[string]string),
	}
	for _, name := range recordedHeaders {
		if v := resp.Header.Get(name); v != "" {
			s.Header[name] = v
		}
	}
	if utf8.Valid(body) {
		s.Body = string(body)
	} else {
		s.RawBody = body
	}
	if err := r.append(s); err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return resp, nil
}

// append writes s as one line. A crash can leave a partial line behind, so
// it starts on a new line if the file does not end with one, and removes
// what it wrote if the write fails.
func (r *Recorder) append(s Snapshot) (err error) {
	line, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	line = append(line, '\n')
	r.mu.Lock()
	defer r.mu.Unlock()
	name := filepath.Join(r.dir, s.FetchedAt.Format(time.DateOnly)+".jsonl")
	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	size := info.Size()
	if size > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, size-1); err != nil {
			return fmt.Errorf("snapshot: %w", err)
		}
		if last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("snapshot: %w", errors.Join(err, f.Truncate(size)))
	}
	return nil
}

// Read returns the snapshots of one file, in recorded order. Lines that
// cannot be read, such as one cut short by a crash, are reported in the
// error, and the rest is still returned.
func Read(name string) ([]Snapshot, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	var out []Snapshot
	var errs []error
	for i, line := range bytes.Split(data, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var s Snapshot
		if err := json.Unmarshal(line, &s); err != nil {
			errs = append(errs, fmt.Errorf("snapshot: %s: line %d: %w", name, i+1, err))
			continue
		}
		out = append(out, s)
	}
	return out, errors.Join(errs...)
}
