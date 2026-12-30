package store

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

// Every write is made twice, as after a lost connection, and then once more
// with something else in it.
func TestLiveProgress(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l := openLive(t, testURL(t))
	if _, err := l.Account(ctx, shadow); err != nil {
		t.Fatal(err)
	}
	twice := func(what string, write func() error) {
		t.Helper()
		for range 2 {
			if err := write(); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
	}
	conflict := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v, want ErrConflict", what, err)
		}
	}
	check := func(what string, want live.Progress) {
		t.Helper()
		if want.Trades == nil {
			want.Trades = []live.Trade{}
		}
		if got, err := l.Progress(ctx, "s"); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: progress = %+v, %v; want %+v", what, got, err, want)
		}
	}
	check("a new account", live.Progress{})

	missed := paper.Decision{Boundary: start.Add(4 * time.Hour), Reason: "missed", At: start.Add(16 * time.Hour)}
	twice("no decision", func() error { return l.Decide(ctx, "s", sha, missed) })
	check("no decision", live.Progress{Last: live.Record{Decision: missed}})

	d := paper.Decision{Boundary: start.Add(16 * time.Hour), Direction: 1, Close: 99.5, Price: 100, At: start.Add(16*time.Hour + 12*time.Second)}
	twice("a decision", func() error { return l.Decide(ctx, "s", sha, d) })
	other := d
	other.Direction = -1
	conflict("another decision", l.Decide(ctx, "s", sha, other))
	want := live.Progress{Last: live.Record{Decision: d}}
	check("a decision", want)

	twice("a flat target", func() error { return l.SetTarget(ctx, "s", d.Boundary, 0, live.ReasonTooSmall, 3) })
	want.Last.Sized, want.Last.TargetReason, want.Last.Equity = true, live.ReasonTooSmall, 3
	check("a flat target", want)
	twice("a target", func() error { return l.SetTarget(ctx, "s", d.Boundary, 100, "", 1000.5) })
	want.Last.Target, want.Last.TargetReason, want.Last.Equity = 100, "", 1000.5
	conflict("a target without a decision", l.SetTarget(ctx, "s", start, 100, "", 1000))

	i := live.Intent{ClientOrderID: 5, Purpose: live.PurposeBoundary, Boundary: d.Boundary, Attempt: 1,
		Order: live.Order{Buy: true, Size: 100, Price: 10100}, CreatedAt: d.At}
	twice("an order", func() error { return l.Intend(ctx, "s", "shadow", i) })
	want.Attempts, want.Open = 1, &i
	check("an order", want)
	second := i
	second.ClientOrderID, second.Attempt = 6, 2
	conflict("a second open order", l.Intend(ctx, "s", "shadow", second))

	at := d.At.Add(time.Second)
	fills := []live.Fill{{TradeID: 5000, At: at, Size: 30, Price: 10010}, {TradeID: 5001, At: at, Size: 20, Price: 10020, Fee: 0.5}}
	conflict("the fills of no order", l.Settle(ctx, "s", 6, live.Executed, at, fills))
	twice("an outcome", func() error { return l.Settle(ctx, "s", 5, live.Executed, at, fills) })
	conflict("another outcome", l.Settle(ctx, "s", 5, live.Expired, at, nil))
	conflict("fewer fills", l.Settle(ctx, "s", 5, live.Executed, at, fills[:1]))
	want.Open, want.Trades = nil, []live.Trade{{Buy: true, Fill: fills[0]}, {Buy: true, Fill: fills[1]}}
	check("an outcome", want)

	twice("the next order", func() error { return l.Intend(ctx, "s", "shadow", second) })
	twice("no fill", func() error { return l.Settle(ctx, "s", 6, live.Expired, at, nil) })
	want.Attempts = 2
	check("the next order", want)
	twice("the equity", func() error { return l.Equity(ctx, "s", at, 1000, 50) })
}

// What is needed to find out what became of an order is there after a crash.
func TestLiveSignedOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l := openLive(t, testURL(t))
	a := shadow
	a.ID, a.Mode, a.InitialEquity = "t", "testnet", 0
	_, err := l.Account(ctx, a)
	if err := errors.Join(err, l.Decide(ctx, "t", sha, paper.Decision{Boundary: start, Direction: 1, Close: 99, Price: 100, At: start})); err != nil {
		t.Fatal(err)
	}
	i := live.Intent{ClientOrderID: 5, Purpose: live.PurposeBoundary, Boundary: start, Attempt: 1, Order: live.Order{Buy: true, Size: 100, Price: 10100}, CreatedAt: start}
	if err := l.Intend(ctx, "t", "testnet", i); err == nil {
		t.Error("stored an order without a signature")
	}
	i.Signed = live.Signed{Key: 200, Nonce: 0, Hash: "abc", Expires: start.Add(30 * time.Second)}
	for range 2 {
		if err := l.Intend(ctx, "t", "testnet", i); err != nil {
			t.Fatal(err)
		}
	}
	other := i
	other.Signed.Hash = "def"
	if err := l.Intend(ctx, "t", "testnet", other); !errors.Is(err, ErrConflict) {
		t.Errorf("another transaction for the same order: %v, want ErrConflict", err)
	}
	if p, err := l.Progress(ctx, "t"); err != nil || p.Open == nil || !reflect.DeepEqual(*p.Open, i) {
		t.Errorf("progress = %+v, %v; want the order %+v", p, err, i)
	}
	if err := l.Settle(ctx, "t", 5, live.Failed, start, nil); err != nil {
		t.Error(err)
	}
}

// If the fills cannot be stored, neither is the outcome.
func TestLiveSettleIsOneStep(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l := openLive(t, testURL(t))
	i := live.Intent{ClientOrderID: 5, Purpose: live.PurposeBoundary, Boundary: start, Attempt: 1, Order: live.Order{Buy: true, Size: 100, Price: 10100}, CreatedAt: start}
	_, err := l.Account(ctx, shadow)
	err = errors.Join(err, l.Decide(ctx, "s", sha, paper.Decision{Boundary: start, Direction: 1, Close: 99, Price: 100, At: start}), l.Intend(ctx, "s", "shadow", i))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(ctx, "s", 5, live.Executed, start, []live.Fill{{TradeID: 1, At: start, Size: 100, Price: 10000}, {TradeID: 2, At: start}}); err == nil {
		t.Error("a fill without a size gave no error")
	}
	if p, err := l.Progress(ctx, "s"); err != nil || p.Open == nil || len(p.Trades) != 0 {
		t.Errorf("progress = %+v, %v; want the order still open and no fills", p, err)
	}
}
