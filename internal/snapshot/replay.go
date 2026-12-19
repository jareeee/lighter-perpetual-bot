package snapshot

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
)

// ErrNotRecorded means a replayed request has no recorded response left.
var ErrNotRecorded = errors.New("snapshot: no recorded response")

// Replayer is an http.RoundTripper that answers from recorded responses
// and never uses the network.
type Replayer struct {
	// Served, if set, is called with each response before it is returned.
	// A replay sets its clock by it.
	Served func(Snapshot)

	mu   sync.Mutex
	left map[string][]Snapshot // by path and query
}

// NewReplayer replays snapshots. Requests with the same path and query get
// the recorded responses in order, each of them once.
//
// A file can hold several boundaries, and a request such as the market list
// looks the same at each of them. To replay one boundary, pass only its
// snapshots, chosen by FetchedAt.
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
	if r.Served != nil {
		r.Served(s)
	}

	header := http.Header{}
	for name, v := range s.Header {
		header.Set(name, v)
	}
	body := []byte(s.Body)
	if s.RawBody != nil {
		body = s.RawBody
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", s.Status, http.StatusText(s.Status)),
		StatusCode:    s.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}
