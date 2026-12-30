package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/settle"
	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
)

// b0 is a boundary of the example strategy.
var b0 = time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)

// exchange is a dummy Lighter with its own clock, which every request moves
// on by a second. The price rises by 1 every 4 hours, or falls.
type exchange struct {
	t       time.Time
	falling bool
	// fail returns an error for a request that gets no response.
	fail func(path string, q map[string]string, at time.Time) error
	// edit changes a response: its body and how long ago it was produced.
	edit func(path, body string) (string, time.Duration)
	log  []string
}

func (e *exchange) Now() time.Time { return e.t }

func (e *exchange) WaitUntil(ctx context.Context, t time.Time) error {
	if t.After(e.t) {
		e.t = t
	}
	return ctx.Err()
}

// close is the close of the 4h candle that opens at t.
func (e *exchange) close(t time.Time) float64 {
	n := t.Sub(b0).Hours() / 4
	if e.falling {
		n = -n
	}
	return 1000 + n
}

func (e *exchange) RoundTrip(req *http.Request) (*http.Response, error) {
	e.t = e.t.Add(time.Second)
	q := map[string]string{}
	for k := range req.URL.Query() {
		q[k] = req.URL.Query().Get(k)
	}
	if e.fail != nil {
		if err := e.fail(req.URL.Path, q, e.t); err != nil {
			return nil, err
		}
	}
	e.log = append(e.log, req.URL.Path+" "+q["resolution"])
	start, _ := strconv.ParseInt(q["start_timestamp"], 10, 64)
	end, _ := strconv.ParseInt(q["end_timestamp"], 10, 64)
	var rows []string
	body := ""
	switch {
	case strings.HasSuffix(req.URL.Path, "/candles"):
		step := map[string]time.Duration{"1h": time.Hour, "4h": 4 * time.Hour}[q["resolution"]]
		for at := time.UnixMilli(start).UTC(); at.UnixMilli() < end; at = at.Add(step) {
			c := e.close(at)
			rows = append(rows, fmt.Sprintf(`{"t": %d, "o": %v, "h": %v, "l": %v, "c": %v, "v": 1, "V": 1, "i": 5}`, at.UnixMilli(), c, c+5, c-5, c))
		}
		body = fmt.Sprintf(`{"code": 200, "r": %q, "c": [%s]}`, q["resolution"], strings.Join(rows, ","))
	case strings.HasSuffix(req.URL.Path, "/fundings"):
		for at := time.UnixMilli(start).UTC().Add(time.Hour); at.UnixMilli() < end && !at.After(e.t); at = at.Add(time.Hour) {
			rows = append(rows, fmt.Sprintf(`{"timestamp": %d, "value": "0.5", "direction": "long"}`, at.Unix()))
		}
		body = fmt.Sprintf(`{"code": 200, "resolution": "1h", "fundings": [%s]}`, strings.Join(rows, ","))
	default:
		body = `{"code": 200, "order_book_details": [{"symbol": "ETH", "market_id": 7, "market_type": "perp", "status": "active",
			"mark_price": "1001", "index_price": "1002", "last_trade_price": 1000, "min_initial_margin_fraction": 1000,
			"maintenance_margin_fraction": 500, "liquidation_fee": "1", "supported_size_decimals": 2, "supported_price_decimals": 2,
			"min_base_amount": "0.01", "min_quote_amount": "10"}]}`
	}
	var age time.Duration
	if e.edit != nil {
		body, age = e.edit(req.URL.Path, body)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Date": {e.t.Add(-age).UTC().Format(http.TimeFormat)}},
		Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

// step takes one step at the exchange's time.
func step(t *testing.T, e *exchange, s paper.State) (paper.State, []paper.Events, error) {
	t.Helper()
	e.log = nil
	return testRunner(t, e).Step(t.Context(), e.t, s)
}

func testRunner(t *testing.T, e *exchange) Runner {
	t.Helper()
	example, _, err := strategy.Load("../../examples/strategy.example.json")
	if err != nil {
		t.Fatal(err)
	}
	return Runner{
		Client:   lighter.New("http://lighter.test", &http.Client{Transport: e}, 0),
		MarketID: 7,
		Strategy: example,
		Rules:    paper.Rules{Leverage: 2, MarginFraction: 0.5},
		Settle:   settle.Rule{Delay: 5 * time.Second, Retry: 5 * time.Second, Limit: 15 * time.Minute, Clock: e},
		Log:      io.Discard,
	}
}

func fresh(at time.Time) paper.State {
	return paper.State{Account: paper.Account{Wallet: 10000}, CheckedTo: at.Truncate(time.Hour)}
}

// held is a long of 10 from the boundary b0.
func held() paper.State {
	return paper.State{CheckedTo: b0, LastBoundary: b0, Account: paper.Account{Wallet: 10000,
		Position: paper.Position{Direction: 1, Quantity: 10, Entry: 1000, OpenedAt: b0.Add(15 * time.Second)}}}
}

// summary lists what the events did.
func summary(events []paper.Events) string {
	var out []string
	for _, ev := range events {
		for _, f := range ev.Fundings {
			out = append(out, fmt.Sprintf("pay %v", f.Payment))
		}
		for _, f := range ev.Fills {
			out = append(out, fmt.Sprintf("%s %+d %v", f.Action, f.Direction, f.Quantity))
		}
		if ev.Decision != nil {
			out = append(out, fmt.Sprintf("decided %s%s", ev.Decision.Boundary.Format("15h"), strings.Repeat(" "+ev.Decision.Reason, min(1, len(ev.Decision.Reason)))))
		}
	}
	return strings.Join(out, ", ")
}

func TestStep(t *testing.T) {
	b1 := b0.Add(12 * time.Hour)
	checkedTo := func(s paper.State, at time.Time) paper.State { s.CheckedTo = at; return s }
	offline := func(from, to time.Time) func(string, map[string]string, time.Time) error {
		return func(_ string, _ map[string]string, at time.Time) error {
			if at.After(from) && at.Before(to) {
				return errors.New("offline")
			}
			return nil
		}
	}
	tests := []struct {
		name  string
		start paper.State
		at    time.Time
		setup func(*exchange)
		want  string
		// The state after.
		checkedTo, lastBoundary time.Time
	}{
		{"a new account at a boundary", fresh(b0), b0, nil, "open +1 10, decided 04h", b0, b0},
		{"falling prices", fresh(b0), b0, func(e *exchange) { e.falling = true }, "open -1 10, decided 04h", b0, b0},
		{"a new account between boundaries", fresh(b0.Add(2 * time.Hour)), b0.Add(2*time.Hour + time.Minute), nil, "", b0.Add(2 * time.Hour), time.Time{}},
		{"an hour later", held(), b0.Add(time.Hour + 5*time.Minute), nil, "pay 5", b0.Add(time.Hour), b0},
		{"three hours at once", held(), b0.Add(3*time.Hour + 5*time.Minute), nil, "pay 5, pay 5, pay 5", b0.Add(3 * time.Hour), b0},
		{"nothing new", held(), b0.Add(30 * time.Minute), nil, "", b0, b0},
		{"the outgoing position pays at the boundary", checkedTo(held(), b1.Add(-time.Hour)), b1, nil, "pay 5, close +1 10, open +1 9.99, decided 16h", b1, b1},
		{"late, but within the limit", checkedTo(held(), b1), b1.Add(14 * time.Minute), nil, "close +1 10, open +1 10, decided 16h", b1, b1},
		{"a new account that slept past two", fresh(b1.Add(-time.Hour)), b1.Add(13 * time.Hour), nil,
			"decided 16h missed, decided 04h missed", b1.Add(13 * time.Hour), b1.Add(12 * time.Hour)},
		{"a new account, too late for this one", fresh(b1), b1.Add(20 * time.Minute), nil, "", b1, time.Time{}},
		{"from a strategy with other hours", func() paper.State {
			s := checkedTo(held(), b1)
			s.LastBoundary = b1.Add(-4 * time.Hour)
			return s
		}(), b1, nil, "close +1 10, open +1 10, decided 16h", b1, b1},
		{"too late", checkedTo(held(), b1), b1.Add(16 * time.Minute), nil, "decided 16h missed", b1, b1},
		{"two missed, then one in time", checkedTo(held(), b1.Add(24*time.Hour)), b1.Add(24 * time.Hour), nil,
			"decided 16h missed, decided 04h missed, close +1 10, open +1 10, decided 16h", b1.Add(24 * time.Hour), b1.Add(24 * time.Hour)},
		{"offline for a while", checkedTo(held(), b1), b1, func(e *exchange) { e.fail = offline(b1, b1.Add(5*time.Minute)) },
			"close +1 10, open +1 10, decided 16h", b1, b1},
		{"offline past the limit", checkedTo(held(), b1), b1, func(e *exchange) { e.fail = offline(b1, b1.Add(time.Hour)) }, "decided 16h not_settled", b1, b1},
		{"funding never comes", checkedTo(held(), b1.Add(-time.Hour)), b1, func(e *exchange) {
			e.fail = func(path string, _ map[string]string, _ time.Time) error {
				if strings.HasSuffix(path, "/fundings") {
					return errors.New("http 502")
				}
				return nil
			}
		}, "decided 16h no_data", b1.Add(-time.Hour), b1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &exchange{t: tt.at}
			if tt.setup != nil {
				tt.setup(e)
			}
			got, events, err := step(t, e, tt.start)
			if err != nil {
				t.Fatal(err)
			}
			if s := summary(events); s != tt.want {
				t.Errorf("events = %q, want %q", s, tt.want)
			}
			if !got.CheckedTo.Equal(tt.checkedTo) || !got.LastBoundary.Equal(tt.lastBoundary) {
				t.Errorf("checked to %v, last boundary %v; want %v, %v", got.CheckedTo, got.LastBoundary, tt.checkedTo, tt.lastBoundary)
			}
		})
	}
}

// The fill must be at a price from after the close settled.
func TestDecisionPrice(t *testing.T) {
	e := &exchange{t: b0}
	_, events, err := step(t, e, fresh(b0))
	if err != nil {
		t.Fatal(err)
	}
	d := events[len(events)-1].Decision
	// Reads at +6s and +11s settle the close, and the prices come at +12s.
	if d.Price != 1000 || d.Close != 999 || !d.At.Equal(b0.Add(12*time.Second)) || events[0].Valuation.Price != 1001 {
		t.Errorf("decision = %+v, valuation %+v", d, events[0].Valuation)
	}
	want := []string{"/candles 4h", "/candles 4h", "/orderBookDetails ", "/candles 4h", "/orderBookDetails "}
	if !reflect.DeepEqual(e.log, want) {
		t.Errorf("requests %q, want %q", e.log, want)
	}
}

// A decision needs no account, so that shadow and live can use the same one.
func TestDecide(t *testing.T) {
	e := &exchange{t: b0, falling: true}
	d, prices, err := testRunner(t, e).Decide(t.Context(), b0)
	want := paper.Decision{Boundary: b0, Direction: -1, Close: 1001, Price: 1000, At: b0.Add(12 * time.Second)}
	if err != nil || d != want {
		t.Errorf("got %+v, %v; want %+v", d, err, want)
	}
	if prices.Mark != 1001 || prices.Last != d.Price || !prices.At.Equal(d.At) {
		t.Errorf("prices = %+v", prices)
	}

	e = &exchange{t: b0, fail: func(string, map[string]string, time.Time) error { return errors.New("offline") }}
	d, prices, err = testRunner(t, e).Decide(t.Context(), b0)
	if err != nil || d != (paper.Decision{Boundary: b0, Reason: ReasonNotSettled}) || prices != (lighter.Prices{}) {
		t.Errorf("offline: got %+v, %+v, %v", d, prices, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if d, _, err := testRunner(t, &exchange{t: b0}).Decide(ctx, b0); !errors.Is(err, context.Canceled) || d != (paper.Decision{}) {
		t.Errorf("interrupted: got %+v, %v", d, err)
	}
}

func TestStepFails(t *testing.T) {
	// The missed boundary is still recorded when the hours cannot be read.
	at := b0.Add(12*time.Hour + 20*time.Minute)
	e := &exchange{t: at, fail: func(string, map[string]string, time.Time) error { return context.DeadlineExceeded }}
	got, events, err := step(t, e, held())
	if err == nil || summary(events) != "decided 16h missed" || !got.LastBoundary.Equal(b0.Add(12*time.Hour)) || !got.CheckedTo.Equal(b0) {
		t.Errorf("got %+v, %q, %v", got, summary(events), err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, which looks as if the run had ended", err)
	}
	if waited := e.t.Sub(at); waited < 15*time.Minute || waited > 16*time.Minute {
		t.Errorf("gave up after %v, want about 15m", waited)
	}
}

func TestStepInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	e := &exchange{t: b0, fail: func(string, map[string]string, time.Time) error { cancel(); return errors.New("cut off") }}
	r := Runner{Client: lighter.New("http://lighter.test", &http.Client{Transport: e}, 0), Log: io.Discard,
		Strategy: strategy.Strategy{CandleStartHourUTC: 16},
		Settle:   settle.Rule{Delay: 0, Retry: time.Second, Limit: time.Minute, Clock: e}}
	// An interrupted boundary is not a decision: the next run can still make it.
	if got, events, err := r.Step(ctx, b0, fresh(b0)); !errors.Is(err, context.Canceled) || events != nil || !got.LastBoundary.IsZero() {
		t.Errorf("got %+v, %v, %v; want canceled and nothing done", got, events, err)
	}
}

func TestNext(t *testing.T) {
	b1 := b0.Add(12 * time.Hour)
	state := func(checkedTo time.Time) paper.State { return paper.State{CheckedTo: checkedTo, LastBoundary: b0} }
	tests := []struct {
		name      string
		checkedTo time.Time
		now       time.Time
		failed    bool
		want      time.Time
	}{
		{"the next hour", b0, b0.Add(time.Minute), false, b0.Add(65 * time.Minute)},
		{"the boundary comes first", b1.Add(-time.Hour), b1.Add(-30 * time.Minute), false, b1},
		{"again after a failure", b0, b0.Add(65 * time.Minute), true, b0.Add(70 * time.Minute)},
		{"a failure just before the boundary", b1.Add(-3 * time.Hour), b1.Add(-time.Minute), true, b1},
		{"the boundary came during the step", b1.Add(-time.Hour), b1.Add(time.Second), false, b1.Add(time.Second)},
		{"the boundary came during a failure", b1.Add(-2 * time.Hour), b1.Add(12 * time.Minute), true, b1.Add(12*time.Minute + 5*time.Second)},
		{"too late for the boundary", b1, b1.Add(16 * time.Minute), false, b1.Add(65 * time.Minute)},
		{"behind without a failure", b0, b0.Add(3 * time.Hour), false, b0.Add(65 * time.Minute)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := testRunner(t, nil).Next(state(tt.checkedTo), tt.now, tt.failed); !got.Equal(tt.want) {
				t.Errorf("Next = %v, want %v", got, tt.want)
			}
		})
	}
}

// Responses that arrive but cannot be used yet are read again.
func TestReadsAgain(t *testing.T) {
	at := b0.Add(3*time.Hour + 5*time.Minute)
	// once edits only the first response for path.
	once := func(path string, edit func(e *exchange, body string) (string, time.Duration)) func(*exchange) {
		return func(e *exchange) {
			done := false
			e.edit = func(p, body string) (string, time.Duration) {
				if done || !strings.HasSuffix(p, path) {
					return body, 0
				}
				done = true
				return edit(e, body)
			}
		}
	}
	// without cuts the middle row out of a list of three.
	without := func(_ *exchange, body string) (string, time.Duration) {
		rows := strings.Split(body, "},{")
		return rows[0] + "},{" + rows[2], 0
	}
	tests := []struct {
		name  string
		setup func(*exchange)
		took  time.Duration
	}{
		{"nothing wrong", func(*exchange) {}, 4 * time.Second},
		{"prices from before the hour", once("/orderBookDetails", func(_ *exchange, body string) (string, time.Duration) { return body, 10 * time.Minute }), 10 * time.Second},
		{"the newest candle is missing", once("/candles", func(_ *exchange, body string) (string, time.Duration) {
			return body[:strings.LastIndex(body, ",{")] + "]}", 0
		}), 10 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &exchange{t: at}
			tt.setup(e)
			got, events, err := step(t, e, held())
			if err != nil || summary(events) != "pay 5, pay 5, pay 5" || !got.CheckedTo.Equal(b0.Add(3*time.Hour)) {
				t.Errorf("got %+v, %q, %v", got, summary(events), err)
			}
			if took := e.t.Sub(at); took != tt.took {
				t.Errorf("took %v, want %v", took, tt.took)
			}
		})
	}
	// The middle hour of three stays incomplete, but the one after it is there.
	for path, want := range map[string]string{"/fundings": "pay 5, pay 0, pay 5", "/candles": "pay 5, pay 5, pay 5"} {
		t.Run("a hole in "+path, func(t *testing.T) {
			e := &exchange{t: at, edit: func(p, body string) (string, time.Duration) {
				if strings.HasSuffix(p, path) {
					return without(nil, body)
				}
				return body, 0
			}}
			got, events, err := step(t, e, held())
			if err != nil || summary(events) != want || !got.CheckedTo.Equal(b0.Add(3*time.Hour)) {
				t.Errorf("got %+v, %q, %v; want %q", got, summary(events), err, want)
			}
		})
	}
	t.Run("a price from before the close settled", func(t *testing.T) {
		e := &exchange{t: b0}
		once("/orderBookDetails", func(_ *exchange, body string) (string, time.Duration) { return body, 3 * time.Second })(e)
		_, events, err := step(t, e, fresh(b0))
		if err != nil || len(events) != 2 {
			t.Fatalf("got %q, %v", summary(events), err)
		}
		if at := events[1].Decision.At.Sub(b0); at != 18*time.Second {
			t.Errorf("filled at +%v, want +18s: the close settled at +11s, and the prices of +9s are too old", at)
		}
	})
	t.Run("asleep during the last read", func(t *testing.T) {
		b1 := b0.Add(12 * time.Hour)
		start := held()
		start.CheckedTo = b1
		e := &exchange{t: b1}
		n := 0
		e.edit = func(path, body string) (string, time.Duration) {
			if n++; n == 5 { // the last one of the step
				e.t = e.t.Add(time.Hour)
			}
			return body, 0
		}
		if _, events, err := step(t, e, start); err != nil || summary(events) != "decided 16h no_data" {
			t.Errorf("got %q, %v; want no decision an hour late", summary(events), err)
		}
	})
}

// A step that starts just before a boundary gives way to it.
func TestHourlyEndsAtTheBoundary(t *testing.T) {
	b1 := b0.Add(12 * time.Hour)
	e := &exchange{t: b1.Add(-3 * time.Minute), fail: func(string, map[string]string, time.Time) error { return errors.New("offline") }}
	if _, _, err := step(t, e, held()); err == nil || e.t.After(b1.Add(10*time.Second)) {
		t.Errorf("error %v at %v, want a failure by %v", err, e.t, b1)
	}
}
