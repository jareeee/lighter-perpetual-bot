package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/store"
)

// fakeLedger keeps one account in memory. The errors in lock and write are
// returned one per call.
type fakeLedger struct {
	state       paper.State
	lock, write []error
	broken      bool
	writes      int
	closed      int
}

func next(errs *[]error) error {
	if len(*errs) == 0 {
		return nil
	}
	err := (*errs)[0]
	*errs = (*errs)[1:]
	return err
}

func (l *fakeLedger) Lock(context.Context, string) error { return next(&l.lock) }

func (l *fakeLedger) Account(_ context.Context, _ string, _ int, capital float64, now time.Time) (paper.State, error) {
	l.state = paper.State{Account: paper.Account{Wallet: capital}, CheckedTo: now}
	return l.state, nil
}

func (l *fakeLedger) Write(ctx context.Context, _, _ string, before, after paper.State, _ []paper.Events) error {
	l.writes++
	if err := next(&l.write); err != nil {
		return err
	}
	if before != l.state {
		return store.ErrConflict
	}
	l.state = after
	return ctx.Err()
}

func (l *fakeLedger) Broken() bool { return l.broken }

func (l *fakeLedger) Close(context.Context) error { l.closed++; return nil }

// useLedger makes every connection reach l, after the errors in open.
func useLedger(t *testing.T, l *fakeLedger, open ...error) {
	t.Helper()
	oldOpen, oldRetry := openLedger, storeRetry
	t.Cleanup(func() { openLedger, storeRetry = oldOpen, oldRetry })
	storeRetry = 0
	openLedger = func(context.Context, string) (ledger, error) {
		if err := next(&open); err != nil {
			return nil, err
		}
		return l, nil
	}
	t.Setenv("DATABASE_URL", "postgres://dummy")
}

// stopClock stands still, and ends the run at the first wait.
type stopClock struct {
	t    time.Time
	stop func()
}

func (c stopClock) Now() time.Time { return c.t }

func (c stopClock) WaitUntil(ctx context.Context, _ time.Time) error { c.stop(); return ctx.Err() }

func TestPaperThenReplay(t *testing.T) {
	paperEnv(t)
	l := &fakeLedger{}
	useLedger(t, l)
	now := time.Date(2026, 1, 2, 6, 5, 0, 0, time.UTC)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	oldClock, oldInterval := paperClock, requestInterval
	t.Cleanup(func() { paperClock, requestInterval = oldClock, oldInterval })
	paperClock, requestInterval = stopClock{now, cancel}, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", now.Format(http.TimeFormat))
		_, _ = w.Write([]byte(`{"code": 200, "order_book_details": [{"symbol": "ETH", "market_id": 7, "market_type": "perp", "status": "active",
			"mark_price": "101", "index_price": "102", "last_trade_price": 100, "min_initial_margin_fraction": 1000,
			"maintenance_margin_fraction": 500, "liquidation_fee": "1", "supported_size_decimals": 2, "supported_price_decimals": 2,
			"min_base_amount": "0.01", "min_quote_amount": "10"}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	if got := paperUntil(ctx, []string{"--strategy", mainStrategy, "--snapshots", dir, "--url", srv.URL}, &stdout, &stderr); got != 0 {
		t.Fatalf("exit code = %d; stderr: %s", got, &stderr)
	}
	const step = "2026-01-02T06:05:00Z  mark 101  equity 1000\n"
	if want := "paper account dummy  strategy f1c38b250aea…\n" + step; stdout.String() != want {
		t.Errorf("stdout = %q, want %q", &stdout, want)
	}
	if !strings.Contains(stderr.String(), "next step at 2026-01-02T07:05:00Z\n") || !strings.Contains(stderr.String(), "interrupted") {
		t.Errorf("stderr = %q", &stderr)
	}
	if l.writes != 1 || l.closed != 1 {
		t.Errorf("%d writes and %d closes, want one of each", l.writes, l.closed)
	}

	// The fake ledger starts a new account each time. The recordings are of
	// the one before.
	paperClock = stopClock{now.Add(time.Hour), cancel}
	stderr.Reset()
	if got := paperUntil(t.Context(), []string{"--strategy", mainStrategy, "--snapshots", dir, "--url", srv.URL}, &stdout, &stderr); got != 1 || !strings.Contains(stderr.String(), "do not end where") {
		t.Errorf("another account: exit code %d; stderr: %s", got, &stderr)
	}

	stdout.Reset()
	if got := run([]string{"replay", "--strategy", mainStrategy, "--snapshots", dir}, &stdout, &stderr); got != 0 || !strings.HasPrefix(stdout.String(), step+"steps 1 (0 failed)") {
		t.Errorf("replay: exit code %d, stdout %q", got, &stdout)
	}
}

func TestPaperUsage(t *testing.T) {
	url := fakeLighter(t, nil)
	tests := []struct {
		name   string
		args   []string
		unset  string
		lock   []error
		open   []error
		want   int
		stderr string
	}{
		{"help", []string{"--help"}, "", nil, nil, 0, "-snapshots"},
		{"extra argument", []string{"now"}, "", nil, nil, 2, "unexpected argument"},
		{"no leverage", nil, "PAPER_LEVERAGE", nil, nil, 2, "PAPER_LEVERAGE is not set"},
		{"no database", nil, "DATABASE_URL", nil, nil, 2, "set DATABASE_URL"},
		{"snapshots not writable", []string{"--snapshots", writeTemp(t, "file", "")}, "", nil, nil, 2, "snapshot"},
		{"cannot connect", nil, "", nil, []error{errors.New("refused")}, 2, "refused"},
		{"account in use", nil, "", []error{store.ErrLocked, store.ErrLocked, store.ErrLocked, store.ErrLocked, store.ErrLocked}, nil, 1, "another process"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			paperEnv(t)
			t.Setenv("STRATEGY_PATH", mainStrategy)
			useLedger(t, &fakeLedger{lock: tt.lock}, tt.open...)
			if tt.unset != "" {
				t.Setenv(tt.unset, "")
			}
			var stdout, stderr bytes.Buffer
			if got := run(append([]string{"paper", "--url", url, "--snapshots", t.TempDir()}, tt.args...), &stdout, &stderr); got != tt.want || !strings.Contains(stderr.String(), tt.stderr) {
				t.Errorf("exit code = %d, want %d; stderr: %s", got, tt.want, &stderr)
			}
		})
	}
}

func TestBookSave(t *testing.T) {
	lost := errors.New("connection lost")
	after := paper.State{Account: paper.Account{Wallet: 1}}
	tests := []struct {
		name   string
		ledger fakeLedger
		open   []error // after the first connection
		want   error
		writes int
	}{
		{"stored", fakeLedger{}, nil, nil, 1},
		{"connection lost", fakeLedger{broken: true, write: []error{lost}}, nil, nil, 2},
		{"database down for a while", fakeLedger{broken: true, write: []error{lost, lost}}, []error{lost, lost}, nil, 3},
		{"lock not free at once", fakeLedger{broken: true, write: []error{lost}, lock: []error{nil, store.ErrLocked}}, nil, nil, 2},
		{"a failure that stays", fakeLedger{write: []error{store.ErrConflict}}, nil, store.ErrConflict, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := tt.ledger
			useLedger(t, &l, append([]error{nil}, tt.open...)...)
			b := newBook("", "", "", io.Discard)
			if err := b.open(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := b.save(t.Context(), paper.State{}, after, nil); !errors.Is(err, tt.want) || l.writes != tt.writes {
				t.Errorf("save = %v after %d writes, want %v after %d", err, l.writes, tt.want, tt.writes)
			}
			if tt.want == nil && l.state != after {
				t.Errorf("stored %+v", l.state)
			}
		})
	}
	t.Run("interrupted while storing", func(t *testing.T) {
		l := &fakeLedger{}
		useLedger(t, l)
		b := newBook("", "", "", io.Discard)
		b.conn = l
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := b.save(ctx, paper.State{}, after, nil); err != nil || l.state != after {
			t.Errorf("save = %v, stored %+v; want the step stored", err, l.state)
		}
	})
}

var _ settle.Clock = stopClock{}

func TestBookOpenInterrupted(t *testing.T) {
	l := &fakeLedger{lock: []error{store.ErrLocked, store.ErrLocked}}
	useLedger(t, l)
	storeRetry = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := newBook("", "", "", io.Discard).open(ctx); !errors.Is(err, context.Canceled) || l.closed != 1 {
		t.Errorf("open = %v after %d closes, want canceled after 1", err, l.closed)
	}
}
