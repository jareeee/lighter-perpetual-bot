package snapshot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

var day = time.Date(2025, 1, 10, 0, 0, 0, 0, time.UTC)

// candleServer answers every request with one dummy 4h candle whose close
// goes up by 1 each time. It dates its responses to when that had closed.
func candleServer(t *testing.T) *httptest.Server {
	t.Helper()
	n := 100
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n++
		w.Header().Set("Date", day.Add(4*time.Hour).Format(http.TimeFormat))
		_, _ = fmt.Fprintf(w, `{"code": 200, "r": "4h", "c": [{"t": %d, "o": 100, "h": 200, "l": 90, "c": %d, "v": 2, "V": 220, "i": 5}]}`, day.UnixMilli(), n)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func fetch(t *testing.T, base string, rt http.RoundTripper) ([]lighter.Candle, error) {
	t.Helper()
	c := lighter.New(base+"/api/v1", &http.Client{Transport: rt}, 0)
	return c.Candles(context.Background(), 7, lighter.Resolution4h, day, day.Add(4*time.Hour))
}

func TestRecordThenReplay(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "dir")
	rec, err := NewRecorder(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec.now = func() time.Time { return day.Add(5 * time.Hour).In(time.FixedZone("", -8*3600)) }
	srv := candleServer(t)
	var live [][]lighter.Candle
	for range 2 {
		got, err := fetch(t, srv.URL, rec)
		if err != nil {
			t.Fatal(err)
		}
		live = append(live, got)
	}

	file := filepath.Join(dir, "2025-01-10.jsonl") // the UTC day
	snaps, err := Read(file)
	if err != nil || len(snaps) != 2 {
		t.Fatalf("Read = %d snapshots, %v; want 2", len(snaps), err)
	}
	if s := snaps[0]; s.Path != "/api/v1/candles" || s.Status != 200 || s.Header["Date"] != "Fri, 10 Jan 2025 04:00:00 GMT" || !s.FetchedAt.Equal(day.Add(5*time.Hour)) {
		t.Errorf("snapshot = %+v", s)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, %v; want 0600", info, err)
	}

	replay := NewReplayer(snaps)
	for i, want := range live {
		got, err := fetch(t, "http://nowhere.invalid", replay)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("replay %d = %+v, %v; want %+v", i, got, err, want)
		}
	}
	if _, err := fetch(t, "http://nowhere.invalid", replay); !errors.Is(err, ErrNotRecorded) {
		t.Errorf("third replay: error = %v, want ErrNotRecorded", err)
	}
}

func TestReplayKeepsResponse(t *testing.T) {
	for _, body := range []string{"<h1>bad & \"gateway\"</h1>\n", "not UTF-8: \xff\xe9", ""} {
		testReplayKeepsResponse(t, body)
	}
}

func testReplayKeepsResponse(t *testing.T, body string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	rec, err := NewRecorder(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	get := func(rt http.RoundTripper) {
		t.Helper()
		resp, err := (&http.Client{Transport: rt}).Get(srv.URL + "/x?a=1&b=2")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if got, _ := io.ReadAll(resp.Body); resp.StatusCode != 502 || string(got) != body || resp.Header.Get("Retry-After") != "2" {
			t.Errorf("response = %d %v %q, want 502 %q", resp.StatusCode, resp.Header, got, body)
		}
	}
	get(rec)
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("files = %v, want 1", files)
	}
	snaps, err := Read(files[0])
	if err != nil {
		t.Fatal(err)
	}
	get(NewReplayer(snaps))
}

func TestRecorderFailsIfItCannotWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gone")
	rec, err := NewRecorder(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := fetch(t, candleServer(t).URL, rec); err == nil || !strings.Contains(err.Error(), "snapshot:") {
		t.Errorf("error = %v, want a snapshot error", err)
	}
}

// A crash in the middle of a write must cost one snapshot, not the day.
func TestPartialLineCostsOneSnapshot(t *testing.T) {
	dir := t.TempDir()
	rec, err := NewRecorder(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	rec.now = func() time.Time { return day }
	srv := candleServer(t)
	file := filepath.Join(dir, "2025-01-10.jsonl")
	if _, err := fetch(t, srv.URL, rec); err != nil {
		t.Fatal(err)
	}
	whole, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(whole, whole[:20]...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fetch(t, srv.URL, rec); err != nil {
		t.Fatal(err)
	}
	snaps, err := Read(file)
	if len(snaps) != 2 || err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("Read = %d snapshots, %v; want 2 and an error for line 2", len(snaps), err)
	}
}
