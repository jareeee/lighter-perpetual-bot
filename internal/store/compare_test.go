package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

func openReader(t *testing.T, url string) *Reader {
	t.Helper()
	r, err := OpenReader(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r
}

func TestReaderChangesNothing(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	r := openReader(t, url)
	if _, _, _, err := r.Pairs(t.Context(), "p", "s"); err == nil {
		t.Error("Pairs found an account in an empty database")
	}
	if got := query(t, r.conn, tables); got != "" {
		t.Errorf("tables = %s, want none", got)
	}
	if _, err := r.conn.Exec(t.Context(), "CREATE TABLE dummy ()"); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("CREATE TABLE = %v, want it refused", err)
	}
}

func TestReaderPairs(t *testing.T) {
	t.Parallel()
	ctx, url := t.Context(), testURL(t)
	s, l, r := open(t, url), openLive(t, url), openReader(t, url)
	if _, err := s.Account(ctx, "p", 3, 1000, start); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := r.Pairs(ctx, "p", "s"); err == nil || !strings.Contains(err.Error(), `no account "s"`) {
		t.Errorf("without an account: %v", err)
	}
	if _, err := l.Account(ctx, shadow); err != nil {
		t.Fatal(err)
	}
	b := func(n int) time.Time { return start.Add(time.Duration(4+12*n) * time.Hour) }
	onPaper := func(n int, sha string, direction int) *paper.Decision {
		t.Helper()
		d := paper.Decision{Boundary: b(n), Direction: direction, Close: 99.5, Price: 100, At: b(n).Add(12 * time.Second)}
		exec(t, s.conn, `INSERT INTO decisions (account_id, boundary, strategy_sha256, direction, settled_close, fill_price, decided_at)
			VALUES ('p', $1, $2, $3, $4, $5, $6)`, d.Boundary, sha, d.Direction, d.Close, d.Price, d.At)
		return &d
	}
	onLive := func(d paper.Decision) *paper.Decision {
		t.Helper()
		if err := l.Decide(ctx, "s", sha, d); err != nil {
			t.Fatal(err)
		}
		return &d
	}
	check := func(what string, want []live.Pair) {
		t.Helper()
		got, sizeDecimals, priceDecimals, err := r.Pairs(ctx, "p", "s")
		if err != nil || !reflect.DeepEqual(got, want) || sizeDecimals != shadow.SizeDecimals || priceDecimals != shadow.PriceDecimals {
			t.Errorf("%s:\n%+v, %d, %d, %v; want\n%+v", what, got, sizeDecimals, priceDecimals, err, want)
		}
	}

	// A database of a newer bot can still be read.
	exec(t, l.conn, "INSERT INTO live_migrations (version) VALUES (999)")
	onPaper(0, sha, 1) // before shadow began
	check("only paper has decided", []live.Pair{})
	want := []live.Pair{
		{Boundary: b(1), Paper: onPaper(1, sha, 1), Live: onLive(paper.Decision{Boundary: b(1), Direction: 1, Close: 99.5, Price: 101, At: b(1).Add(13 * time.Second)})},
		{Boundary: b(2), Live: onLive(paper.Decision{Boundary: b(2), Reason: "missed", At: b(3)})},
		{Boundary: b(3), Paper: onPaper(3, strings.Repeat("e", 64), -1), Live: onLive(paper.Decision{Boundary: b(3), Direction: -1, Close: 99.5, Price: 101, At: b(3)}), OtherStrategy: true},
		{Boundary: b(4), Paper: onPaper(4, sha, 0)},
	}
	if err := l.SetTarget(ctx, "s", b(1), 300, "", 1000); err != nil {
		t.Fatal(err)
	}
	i := live.Intent{ClientOrderID: 5, Purpose: live.PurposeBoundary, Boundary: b(1), Attempt: 1, Order: live.Order{Buy: true, Size: 300, Price: 1015}, CreatedAt: b(1)}
	if err := l.Intend(ctx, "s", "shadow", i); err != nil {
		t.Fatal(err)
	}
	at := b(1).Add(20 * time.Second)
	fills := []live.Fill{{TradeID: 501, At: at, Size: 100, Price: 1010, Fee: 0.1}, {TradeID: 502, At: at, Size: 200, Price: 1011}}
	if err := l.Settle(ctx, "s", 5, live.Executed, at, fills); err != nil {
		t.Fatal(err)
	}
	want[0].Trades = []live.Trade{{Buy: true, Fill: fills[0]}, {Buy: true, Fill: fills[1]}}
	check("both", want)
}
