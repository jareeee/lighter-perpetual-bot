package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/store"
)

// simulation is a dummy Lighter with its own clock, which every request
// moves on by a second. It is the settle.Clock of a run, and ends the run at
// the first wait for a time after end.
type simulation struct {
	mu   sync.Mutex
	now  time.Time
	end  time.Time
	stop func()
	// broken says when the market's details cannot be read, if it is set.
	broken func(now time.Time) bool
}

func (s *simulation) Now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

func (s *simulation) WaitUntil(ctx context.Context, t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.After(s.end) {
		s.stop()
	} else if t.After(s.now) {
		s.now = t
	}
	return ctx.Err()
}

// price goes up and down over some days, so the strategy changes its mind.
func price(t time.Time) float64 {
	return math.Round((1000+50*math.Sin(float64(t.Unix())/86400*1.7))*100) / 100
}

func (s *simulation) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.now = s.now.Add(time.Second)
	now := s.now
	s.mu.Unlock()
	w.Header().Set("Date", now.UTC().Format(http.TimeFormat))
	q := r.URL.Query()
	start, _ := strconv.ParseInt(q.Get("start_timestamp"), 10, 64)
	end, _ := strconv.ParseInt(q.Get("end_timestamp"), 10, 64)
	var rows []string
	switch r.URL.Path {
	case "/candles":
		step := map[string]time.Duration{"1h": time.Hour, "4h": 4 * time.Hour}[q.Get("resolution")]
		for at := time.UnixMilli(start); at.UnixMilli() < end; at = at.Add(step) {
			c := price(at.Add(step))
			rows = append(rows, fmt.Sprintf(`{"t": %d, "o": %v, "h": %v, "l": %v, "c": %v, "v": 1, "V": 1, "i": 5}`, at.UnixMilli(), c, c+1, c-1, c))
		}
		_, _ = fmt.Fprintf(w, `{"code": 200, "r": %q, "c": [%s]}`, q.Get("resolution"), strings.Join(rows, ","))
	case "/fundings":
		for at := time.UnixMilli(start).Add(time.Hour); at.UnixMilli() < end && !at.After(now); at = at.Add(time.Hour) {
			rows = append(rows, fmt.Sprintf(`{"timestamp": %d, "value": "0.01", "direction": "long"}`, at.Unix()))
		}
		_, _ = fmt.Fprintf(w, `{"code": 200, "resolution": "1h", "fundings": [%s]}`, strings.Join(rows, ","))
	case "/orderBookOrders":
		p := price(now)
		_, _ = fmt.Fprintf(w, `{"code": 200, "asks": [{"price": "%.2f", "remaining_base_amount": "100"}], "bids": [{"price": "%.2f", "remaining_base_amount": "100"}]}`, p+0.1, p-0.1)
	default:
		if s.broken != nil && s.broken(now) {
			_, _ = w.Write([]byte("<html>"))
			return
		}
		p := price(now)
		_, _ = fmt.Fprintf(w, `{"code": 200, "order_book_details": [{"symbol": "ETH", "market_id": 7, "market_type": "perp", "status": "active",
			"mark_price": "%v", "index_price": "%v", "last_trade_price": %v, "min_initial_margin_fraction": 1000,
			"maintenance_margin_fraction": 500, "liquidation_fee": "1", "supported_size_decimals": 2, "supported_price_decimals": 2,
			"min_base_amount": "0.01", "min_quote_amount": "10"}]}`, p, p, p)
	}
}

// fakeShadow keeps one account in memory.
type fakeShadow struct {
	fakeLedger
	account  store.LiveAccount
	progress live.Progress
	settle   []error // one per call of Settle
}

func (l *fakeShadow) Account(_ context.Context, a store.LiveAccount) (store.LiveAccount, error) {
	if l.account.ID == "" {
		l.account = a
	}
	return l.account, nil
}

func (l *fakeShadow) Progress(context.Context, string) (live.Progress, error) { return l.progress, nil }

func (l *fakeShadow) Decide(_ context.Context, _, _ string, d paper.Decision) error {
	l.progress.Last, l.progress.Attempts = live.Record{Decision: d}, 0
	return nil
}

func (l *fakeShadow) SetTarget(_ context.Context, _ string, _ time.Time, target int64, reason live.Reason, equity float64) error {
	last := &l.progress.Last
	last.Sized, last.Target, last.TargetReason, last.Equity = true, target, reason, equity
	return nil
}

func (l *fakeShadow) Intend(_ context.Context, _, _ string, i live.Intent) error {
	l.progress.Open, l.progress.Attempts = &i, i.Attempt
	return nil
}

func (l *fakeShadow) Settle(_ context.Context, _ string, _ int64, _ live.Outcome, _ time.Time, fills []live.Fill) error {
	if err := next(&l.settle); err != nil {
		return err
	}
	for _, f := range fills {
		l.progress.Trades = append(l.progress.Trades, live.Trade{Buy: l.progress.Open.Order.Buy, Fill: f})
	}
	l.progress.Open = nil
	return nil
}

func (l *fakeShadow) Equity(context.Context, string, time.Time, float64, int64) error { return nil }

func shadowEnv(t *testing.T, l *fakeShadow) {
	t.Helper()
	for name, value := range map[string]string{
		"LIVE_LEVERAGE": "2", "LIVE_MARGIN_FRACTION": "0.5", "LIVE_MAX_POSITION": "5000", "LIVE_MIN_EQUITY": "100", "LIVE_SLIPPAGE": "0.01",
		"LIVE_CLOSE_SLIPPAGE": "0.05", "SHADOW_ACCOUNT_ID": "dummy", "SHADOW_INITIAL_EQUITY": "1000", "DATABASE_URL": "postgres://dummy",
	} {
		t.Setenv(name, value)
	}
	oldOpen, oldClock, oldInterval, oldRetry := openShadow, shadowClock, shadowInterval, storeRetry
	t.Cleanup(func() { openShadow, shadowClock, shadowInterval, storeRetry = oldOpen, oldClock, oldInterval, oldRetry })
	shadowInterval, storeRetry = 0, 0
	openShadow = func(context.Context, string) (shadowLedger, error) { return l, nil }
}

// Shadow must decide like paper on the same market. This is what the live bot
// will be judged by.
func TestShadowDecidesLikePaper(t *testing.T) {
	paperEnv(t)
	useLedger(t, &fakeLedger{})
	l := &fakeShadow{}
	shadowEnv(t, l)
	oldClock, oldInterval := paperClock, requestInterval
	t.Cleanup(func() { paperClock, requestInterval = oldClock, oldInterval })
	requestInterval = 0

	start := time.Date(2026, 1, 2, 3, 30, 0, 0, time.UTC)
	trade := func(command func(context.Context, *simulation, []string, *bytes.Buffer, *bytes.Buffer) int) [][]string {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		sim := &simulation{now: start, end: start.Add(4 * 24 * time.Hour), stop: cancel}
		srv := httptest.NewServer(sim)
		defer srv.Close()
		var stdout, stderr bytes.Buffer
		if got := command(ctx, sim, []string{"--strategy", mainStrategy, "--snapshots", t.TempDir(), "--url", srv.URL}, &stdout, &stderr); got != 0 {
			t.Fatalf("exit code = %d; stderr: %s", got, &stderr)
		}
		return regexp.MustCompile(`(?m)^(\S+)  direction (\S+)`).FindAllStringSubmatch(stdout.String(), -1)
	}
	onPaper := trade(func(ctx context.Context, sim *simulation, args []string, stdout, stderr *bytes.Buffer) int {
		paperClock = sim
		return paperUntil(ctx, args, stdout, stderr)
	})
	inShadow := trade(func(ctx context.Context, sim *simulation, args []string, stdout, stderr *bytes.Buffer) int {
		shadowClock = sim
		return shadowUntil(ctx, args, stdout, stderr)
	})
	if len(onPaper) != 8 || fmt.Sprint(onPaper) != fmt.Sprint(inShadow) {
		t.Errorf("paper decided\n%v, shadow\n%v; want the same 8", onPaper, inShadow)
	}
	directions := map[string]bool{}
	for _, d := range onPaper {
		directions[d[2]] = true
	}
	if len(directions) < 2 {
		t.Errorf("directions %v, want more than one or the test shows little", directions)
	}
	if len(l.progress.Trades) < 3 || l.progress.Open != nil || l.closed != 1 {
		t.Errorf("%d trades, open order %+v, closed %d times", len(l.progress.Trades), l.progress.Open, l.closed)
	}
}

func TestShadowStops(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		set    map[string]string
		ledger fakeShadow
		want   int
		stderr string
	}{
		{"help", []string{"--help"}, nil, fakeShadow{}, 0, "-snapshots"},
		{"extra argument", []string{"now"}, nil, fakeShadow{}, 2, "unexpected argument"},
		{"no lowest equity", nil, map[string]string{"LIVE_MIN_EQUITY": ""}, fakeShadow{}, 2, "LIVE_MIN_EQUITY is not set"},
		{"leverage above the market's", nil, map[string]string{"LIVE_LEVERAGE": "11"}, fakeShadow{}, 2, "LIVE_LEVERAGE is above"},
		{"no database", nil, map[string]string{"DATABASE_URL": ""}, fakeShadow{}, 2, "set DATABASE_URL"},
		{"account in use", nil, nil, fakeShadow{fakeLedger: fakeLedger{lock: []error{store.ErrLocked, store.ErrLocked, store.ErrLocked, store.ErrLocked, store.ErrLocked}}}, 1, "another process"},
		{"a write that contradicts the database", nil, nil, fakeShadow{settle: []error{store.ErrConflict}}, 1, "not in the state"},
		{"a connection lost while writing", nil, nil, fakeShadow{fakeLedger: fakeLedger{broken: true}, settle: []error{errors.New("cut off")}}, 0, "cut off; trying again"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shadowEnv(t, &tt.ledger)
			t.Setenv("STRATEGY_PATH", mainStrategy)
			for name, value := range tt.set {
				t.Setenv(name, value)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			start := time.Date(2026, 1, 2, 4, 1, 0, 0, time.UTC)
			sim := &simulation{now: start, end: start.Add(time.Hour), stop: cancel}
			shadowClock = sim
			srv := httptest.NewServer(sim)
			defer srv.Close()
			var stdout, stderr bytes.Buffer
			got := shadowUntil(ctx, append([]string{"--url", srv.URL, "--snapshots", t.TempDir()}, tt.args...), &stdout, &stderr)
			if got != tt.want || !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("exit code = %d, want %d; stderr: %s", got, tt.want, &stderr)
			}
		})
	}
}

// A boundary must not be missed because the market's rules cannot be read
// before it.
func TestShadowKeepsTheRules(t *testing.T) {
	l := &fakeShadow{}
	shadowEnv(t, l)
	oldLead := specsLead
	t.Cleanup(func() { specsLead = oldLead })
	specsLead = 20 * time.Millisecond // it passes in real time

	boundary := time.Date(2026, 1, 2, 16, 0, 0, 0, time.UTC)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sim := &simulation{now: boundary.Add(-time.Hour), end: boundary.Add(time.Hour), stop: cancel, broken: func(now time.Time) bool {
		return now.After(boundary.Add(-time.Minute)) && now.Before(boundary.Add(4*time.Second))
	}}
	shadowClock = sim
	srv := httptest.NewServer(sim)
	defer srv.Close()
	var stdout, stderr bytes.Buffer
	got := shadowUntil(ctx, []string{"--strategy", mainStrategy, "--url", srv.URL, "--snapshots", t.TempDir()}, &stdout, &stderr)
	if got != 0 || !strings.Contains(stderr.String(), "earlier rules") || !strings.Contains(stdout.String(), "2026-01-02T16:00:00Z  direction ") {
		t.Errorf("exit code = %d; stdout: %s; stderr: %s", got, &stdout, &stderr)
	}
}
