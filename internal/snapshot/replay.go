package snapshot

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// ErrNotRecorded means a replayed request has no recorded response left.
var ErrNotRecorded = errors.New("snapshot: no recorded response")

// Replayer is an http.RoundTripper that answers from recorded responses
// and never uses the network.
type Replayer struct {
	mu   sync.Mutex
	left map[string][]Snapshot // by path and query
}

// NewReplayer replays snapshots. Requests with the same path and query get
// the recorded responses in order, each of them once.
func NewReplayer(snapshots []Snapshot) *Replayer {
	r := &Replayer{left: make(map[string][]Snapshot)}
	for _, s := range snapshots {
		key := s.Path + "?" + s.Query
		r.left[key] = append(r.left[key], s)
	}
	return r
}

// RoundTrip answers req with the next recorded response to it. The host is
// ignored.
func (r *Replayer) RoundTrip(req *http.Request) (*http.Response, error) {
	key := req.URL.Path + "?" + req.URL.RawQuery
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.left[key]) == 0 {
		return nil, fmt.Errorf("%w for %s", ErrNotRecorded, key)
	}
	s := r.left[key][0]
	r.left[key] = r.left[key][1:]

	header := http.Header{}
	if s.Date != "" {
		header.Set("Date", s.Date)
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", s.Status, http.StatusText(s.Status)),
		StatusCode:    s.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(s.Body)),
		ContentLength: int64(len(s.Body)),
		Request:       req,
	}, nil
}
