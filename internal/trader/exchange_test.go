package trader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/signer"
)

var (
	errLost   = fmt.Errorf("the connection was lost: %w", io.ErrUnexpectedEOF)
	errStatus = errors.New("unknown status")
)

// sent is an order on its way to the exchange, or done.
type sent struct {
	id      int64
	o       live.Order
	nonce   int64
	expires time.Time
	due     time.Time // when it executes, if it still can
	tx      lighter.Tx
	filled  int64
	done    time.Time
}

// fakeLighter is an exchange with a price of 100 and a clock of its own, 7
// seconds ahead of the bot's. It executes an order only with the next nonce
// and before its expiry, as Lighter does.
type fakeLighter struct {
	w        *world
	position int64
	orders   []*sent
	nonce    int64
	open     int // foreign open orders
	sends    int

	// The faults, each for the first order alone.
	delay     time.Duration // before it executes
	refused   bool          // sendTx drops it
	noAnswer  bool          // sendTx loses its answer
	fails     bool          // it has no effect
	keepNonce bool          // a failed order does not use up its nonce
	size      int64         // the most that fills; -1 for nothing
	txLag     time.Duration // how long the lookups are behind
	nonceLag  time.Duration
	oldNonce  bool  // the first read after its expiry is an old copy
	status    error // of every lookup of an order
	tradesLag time.Duration
	slip      float64 // how far beyond 100 it fills
	posLag    time.Duration
	down      time.Duration // how long nothing answers after the first order
	forget    bool          // the lookup never knows the first order
}

const ahead = 7 * time.Second

func (f *fakeLighter) now() time.Time { return f.w.now.Add(ahead) }

// run executes what is due.
func (f *fakeLighter) run() {
	for n, s := range f.orders {
		if !s.done.IsZero() || s.due.After(f.now()) {
			continue
		}
		s.done = s.due
		first := n == 0
		if s.nonce != f.nonce || !s.due.Before(s.expires) {
			s.tx.Status = lighter.TxNotFound // dropped without a trace
			continue
		}
		if first && f.fails {
			s.tx = lighter.Tx{Status: lighter.TxFailed, Nonce: s.nonce, Reason: "dummy"}
			if !f.keepNonce {
				f.nonce++
			}
			continue
		}
		f.nonce++
		s.tx, s.filled = lighter.Tx{Status: lighter.TxExecuted, Nonce: s.nonce}, s.o.Size
		if first && f.size != 0 {
			s.filled = max(0, min(s.filled, f.size))
		}
		if s.o.Buy {
			f.position += s.filled
		} else {
			f.position -= s.filled
		}
	}
}

// ask passes a second and is false while nothing answers.
func (f *fakeLighter) ask() bool {
	f.w.now = f.w.now.Add(time.Second)
	f.run()
	return len(f.orders) == 0 || f.now().After(f.orders[0].due.Add(f.down)) || f.down == 0
}

func (f *fakeLighter) fresh(after time.Time) error {
	if !after.IsZero() && !f.now().After(after.Add(2*time.Second)) {
		return lighter.ErrStale
	}
	return nil
}

func (f *fakeLighter) Account(_ context.Context, _ int64, after time.Time) (lighter.Account, error) {
	if !f.ask() {
		return lighter.Account{}, errLost
	}
	position := f.position
	if len(f.orders) > 0 && f.now().Before(f.orders[0].done.Add(f.posLag)) {
		position = 0 // as before the first order
	}
	return lighter.Account{Equity: 1000, Orders: f.open, At: f.now(), Positions: []lighter.Position{{MarketID: 7, Size: float64(position) / 100}}}, f.fresh(after)
}

func (f *fakeLighter) Book(ctx context.Context, _ int, after time.Time) (lighter.Book, error) {
	if !f.ask() {
		return lighter.Book{}, errLost
	}
	b, _ := f.w.book(ctx, time.Time{})
	b.At = f.now()
	return b, f.fresh(after)
}

func (f *fakeLighter) NextNonce(_ context.Context, _ int64, _ uint8, after time.Time) (int64, error) {
	if !f.ask() {
		return 0, errLost
	}
	if len(f.orders) > 0 && f.oldNonce && f.now().After(f.orders[0].expires) {
		f.oldNonce = false
		if !after.IsZero() {
			return 0, lighter.ErrStale
		}
		return f.orders[0].nonce, nil
	}
	nonce := f.nonce
	if len(f.orders) > 0 && nonce > f.orders[0].nonce && f.now().Before(f.orders[0].done.Add(f.nonceLag)) {
		nonce = f.orders[0].nonce
	}
	return nonce, f.fresh(after)
}

// The fake's transactions are their own hash and content.
func hash(nonce, id int64) string { return fmt.Sprintf("%d-%d", nonce, id) }

func (f *fakeLighter) find(id int64) *sent {
	for _, s := range f.orders {
		if s.id == id {
			return s
		}
	}
	return nil
}

func (f *fakeLighter) Send(_ context.Context, _ uint8, info string) (string, error) {
	f.sends++
	f.run()
	s := f.w.signed[info]
	s.due = f.now()
	first := len(f.orders) == 0
	f.orders = append(f.orders, s)
	if first {
		s.due = s.due.Add(f.delay)
		if f.refused {
			s.due, s.done = f.now(), f.now()
			return "", errLost
		}
		if f.noAnswer {
			return "", errLost
		}
	}
	return info, nil
}

func (f *fakeLighter) Tx(_ context.Context, h string, after time.Time) (lighter.Tx, error) {
	if !f.ask() {
		return lighter.Tx{}, errLost
	}
	tx := lighter.Tx{}
	for n, s := range f.orders {
		if hash(s.nonce, s.id) == h && !s.done.IsZero() && (n > 0 || !f.forget && !f.now().Before(s.done.Add(f.txLag))) {
			tx = s.tx
		}
	}
	tx.At = f.now()
	return tx, f.fresh(after)
}

func (f *fakeLighter) Order(_ context.Context, token string, _, id int64, after time.Time) (lighter.Order, bool, error) {
	if !f.ask() || token == "" {
		return lighter.Order{}, false, errLost
	}
	if f.status != nil {
		return lighter.Order{}, false, f.status
	}
	s := f.find(id)
	if s == nil || s.tx.Status != lighter.TxExecuted {
		return lighter.Order{At: f.now()}, false, f.fresh(after)
	}
	return lighter.Order{ID: 1000 + id, MarketID: 7, Status: "filled", Filled: float64(s.filled) / 100, At: f.now()}, true, f.fresh(after)
}

// Trades splits what filled in two.
func (f *fakeLighter) Trades(_ context.Context, token string, _, orderID int64, after time.Time) ([]lighter.Trade, error) {
	if !f.ask() || token == "" {
		return nil, errLost
	}
	s := f.find(orderID - 1000)
	one := lighter.Trade{ID: orderID * 10, At: s.done, MarketID: 7, Buy: s.o.Buy, Size: 0.01, Price: 100}
	if s == f.orders[0] {
		one.Price += f.slip
	}
	two := one
	two.ID, two.Size = one.ID+1, float64(s.filled-1)/100
	if s == f.orders[0] && f.now().Before(s.done.Add(f.tradesLag)) {
		return []lighter.Trade{one}, f.fresh(after)
	}
	return []lighter.Trade{two, one}, f.fresh(after)
}

// fakeKey signs nothing. It remembers what it was asked to sign.
type fakeKey struct{ w *world }

func (k fakeKey) Order(_ int, id int64, o live.Order, nonce int64, expires time.Time) (signer.Tx, error) {
	h := hash(nonce, id)
	k.w.signed[h] = &sent{id: id, o: o, nonce: nonce, expires: expires}
	return signer.Tx{Type: 14, Info: h, Hash: h}, nil
}

func (k fakeKey) AuthToken(time.Time) (string, error) { return "dummy", nil }

// stepLive is step with the live venue.
func (w *world) stepLive(f *fakeLighter) error {
	e := &Exchange{API: f, Signer: fakeKey{w}, Key: 5, MarketID: 7, Market: market, Clock: w, Log: io.Discard, Position: w.position()}
	t := Trader{
		Decide: func(_ context.Context, b time.Time) (paper.Decision, error) {
			return paper.Decision{Boundary: b, Direction: w.direction, Close: 99, Price: 100, At: w.now}, nil
		},
		StartHour: 4, Limits: live.Limits{Leverage: 2, MarginFraction: 0.5, MaxPosition: 5000, MinEquity: 100}, Slippage: 0.01,
		Market: market, Venue: e, Ledger: w, Clock: w, Limit: 15 * time.Minute, Retry: 5 * time.Second, Log: io.Discard,
	}
	w.log = nil
	p := w.progress
	p.Trades = slices.Clone(p.Trades)
	return t.Step(w.t.Context(), w.now, w.created, p)
}

// position is what the stored fills lead to.
func (w *world) position() (steps int64) {
	for _, trade := range w.progress.Trades {
		if trade.Buy {
			steps += trade.Size
		} else {
			steps -= trade.Size
		}
	}
	return steps
}

func newLive(t *testing.T, change func(*fakeLighter)) (*world, *fakeLighter) {
	w := newWorld(t, 1)
	w.signed = map[string]*sent{}
	f := &fakeLighter{w: w, nonce: 1000}
	change(f)
	return w, f
}

// One fault at a time. A step either brings the ledger and the exchange to
// the right position, or it is an error and sends nothing more.
func TestExchangeFaults(t *testing.T) {
	const target = 1000
	tests := []struct {
		name   string
		fault  func(*fakeLighter)
		orders int   // that were sent
		err    error // of the first step
		again  error // of a second step, if the first gave an error
	}{
		{"none", func(*fakeLighter) {}, 1, nil, nil},
		{"an answer that was lost", func(f *fakeLighter) { f.noAnswer = true }, 1, nil, nil},
		{"executed just before the expiry", func(f *fakeLighter) { f.noAnswer, f.delay = true, 27*time.Second }, 1, nil, nil},
		{"executed after the expiry", func(f *fakeLighter) { f.delay = 31 * time.Second }, 2, nil, nil},
		{"refused", func(f *fakeLighter) { f.refused = true }, 2, nil, nil},
		{"failed", func(f *fakeLighter) { f.fails = true }, 2, nil, nil},
		{"failed and left its nonce", func(f *fakeLighter) { f.fails, f.keepNonce = true, true }, 2, nil, nil},
		{"filled in part", func(f *fakeLighter) { f.size = 300 }, 2, nil, nil},
		{"filled nothing", func(f *fakeLighter) { f.size = -1 }, 2, nil, nil},
		{"a slow lookup", func(f *fakeLighter) { f.txLag = 8 * time.Second }, 1, nil, nil},
		{"a slow lookup of an order that executed late", func(f *fakeLighter) { f.delay, f.txLag = 27*time.Second, 9*time.Second }, 1, nil, nil},
		{"slow lookups of an order that executed late", func(f *fakeLighter) { f.delay, f.txLag, f.nonceLag = 27*time.Second, 12*time.Second, 12*time.Second }, 1, nil, nil},
		{"an old copy of the nonce", func(f *fakeLighter) { f.delay, f.txLag, f.oldNonce = 27*time.Second, 25*time.Second, true }, 1, nil, nil},
		{"an answer that makes no sense", func(f *fakeLighter) { f.status = errStatus }, 1, ErrUnsettled, ErrUnsettled},
		{"slow trades", func(f *fakeLighter) { f.tradesLag = 20 * time.Second }, 1, nil, nil},
		{"filled beyond its limit", func(f *fakeLighter) { f.slip = 2 }, 1, ErrUnsettled, ErrUnsettled},
		{"a slow account", func(f *fakeLighter) { f.posLag = 20 * time.Second }, 1, nil, nil},
		{"an account that stays wrong", func(f *fakeLighter) { f.posLag = time.Hour }, 1, ErrForeign, ErrForeign},
		{"no answers for a minute", func(f *fakeLighter) { f.down = time.Minute }, 1, nil, nil},
		{"no answers for 3 minutes", func(f *fakeLighter) { f.down = 3 * time.Minute }, 1, errLost, nil},
		{"the lookup never knows it", func(f *fakeLighter) { f.forget = true }, 1, ErrUnsettled, ErrUnsettled},
		{"someone else's order", func(f *fakeLighter) { f.open = 1 }, 0, ErrForeign, ErrForeign},
		{"someone else's position", func(f *fakeLighter) { f.position = 5 }, 0, ErrForeign, ErrForeign},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, f := newLive(t, tt.fault)
			err := w.stepLive(f)
			if !errors.Is(err, tt.err) || (err == nil) != (tt.err == nil) || errors.Is(err, ErrUnsettled) != errors.Is(tt.err, ErrUnsettled) {
				t.Fatalf("error %v, want %v; stored %q", err, tt.err, w.log)
			}
			if err != nil {
				if err = w.stepLive(f); !errors.Is(err, tt.again) || (err == nil) != (tt.again == nil) {
					t.Fatalf("a second step: %v, want %v; stored %q", err, tt.again, w.log)
				}
			}
			if f.sends != tt.orders {
				t.Errorf("%d orders sent, want %d", f.sends, tt.orders)
			}
			if err == nil && (f.position != target || w.position() != target || w.progress.Open != nil) {
				t.Errorf("the exchange is at %d and the ledger at %d, want %d; open %+v", f.position, w.position(), target, w.progress.Open)
			}
		})
	}
}

// Selling, closing and opening the other side.
func TestExchangeFlips(t *testing.T) {
	w, f := newLive(t, func(*fakeLighter) {})
	for n, direction := range []int{1, -1, 0} {
		w.now, w.direction = b0.Add(time.Duration(n)*12*time.Hour), direction
		want := int64(direction) * 1000
		if err := w.stepLive(f); err != nil || f.position != want || w.position() != want {
			t.Errorf("direction %d: %v; the exchange is at %d and the ledger at %d", direction, err, f.position, w.position())
		}
	}
	if f.sends != 4 {
		t.Errorf("%d orders, want 4: open, close, open, close", f.sends)
	}
}

// Ending the process at any write or while sending, and starting again some
// time later, leads to the same position and never to an order twice.
func TestExchangeAfterACrash(t *testing.T) {
	w, f := newLive(t, func(*fakeLighter) {})
	if err := w.stepLive(f); err != nil {
		t.Fatal(err)
	}
	writes := slices.Clone(w.log)
	for _, what := range writes {
		for _, when := range []string{"before ", "after "} {
			for _, later := range []time.Duration{time.Second, 25 * time.Second, 5 * time.Minute} {
				w, f := newLive(t, func(*fakeLighter) {})
				w.cut = when + what
				if err := w.stepLive(f); !errors.Is(err, errCut) {
					t.Fatalf("%s: %v", w.cut, err)
				}
				cut := w.cut
				w.cut, w.now = "", w.now.Add(later)
				if err := w.stepLive(f); err != nil || f.position != 1000 || w.position() != 1000 || f.sends != 1 {
					t.Errorf("%s, %v later: %v; the exchange is at %d, the ledger at %d, with %d orders", cut, later, err, f.position, w.position(), f.sends)
				}
			}
		}
	}
	// The order is on its way, and nobody waits for it any more.
	for _, later := range []time.Duration{time.Second, 25 * time.Second, 5 * time.Minute} {
		w, f := newLive(t, func(f *fakeLighter) { f.delay, f.noAnswer = 27*time.Second, true })
		w.cut = "waiting for an order"
		if err := w.stepLive(f); !errors.Is(err, errCut) || f.sends != 1 || f.position != 0 || w.progress.Open == nil {
			t.Fatalf("%v after %d orders, at %d, open %+v", err, f.sends, f.position, w.progress.Open)
		}
		w.cut, w.now = "", w.now.Add(later)
		if err := w.stepLive(f); err != nil || f.position != 1000 || w.position() != 1000 || f.sends != 1 {
			t.Errorf("on its way, %v later: %v; the exchange is at %d, the ledger at %d, with %d orders", later, err, f.position, w.position(), f.sends)
		}
	}
}

func TestPlaceRefusesAnotherOrder(t *testing.T) {
	w, f := newLive(t, func(*fakeLighter) {})
	e := &Exchange{API: f, Signer: fakeKey{w}, MarketID: 7, Market: market, Clock: w, Log: io.Discard}
	i := live.Intent{ClientOrderID: 1, Order: live.Order{Buy: true, Size: 100, Price: 1010}}
	if _, err := e.Sign(i); err == nil {
		t.Error("signed without an order book")
	}
	if _, err := e.Book(t.Context(), time.Time{}); err != nil {
		t.Fatal(err)
	}
	signed, err := e.Sign(i)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Place(t.Context(), i); err == nil || f.sends != 0 {
		t.Errorf("placed an order without a signature, %v", err)
	}
	if _, err := e.Place(t.Context(), signed); err == nil || f.sends != 0 {
		t.Errorf("placed an order after another was tried, %v", err)
	}
}
