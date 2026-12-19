package paper

import (
	"math"
	"testing"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

func TestPayFunding(t *testing.T) {
	position := func(direction int) Position {
		return Position{Direction: direction, Quantity: 4, Entry: 100, OpenedAt: t0}
	}
	tests := []struct {
		name            string
		position        Position
		after           time.Duration // from the open to the payment
		longPays        float64
		payment, wallet float64
		paid            bool
	}{
		{"long pays", position(1), time.Hour, 0.5, 2, 98, true},
		{"short receives", position(-1), time.Hour, 0.5, -2, 102, true},
		{"long receives", position(1), time.Hour, -0.5, -2, 102, true},
		{"short pays", position(-1), time.Hour, -0.5, 2, 98, true},
		{"a short with nothing to pay", position(-1), time.Hour, 0, 0, 100, true},
		{"a long with nothing to pay", position(1), time.Hour, math.Copysign(0, -1), 0, 100, true},
		{"just after the open", position(1), time.Second, 0.5, 2, 98, true},
		{"at the open", position(1), 0, 0.5, 0, 100, false},
		{"before the open", position(1), -time.Hour, 0.5, 0, 100, false},
		{"no position", Position{}, time.Hour, 0.5, 0, 100, false},
		{"more than the wallet", position(1), time.Hour, 50, 200, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			at := t0.Add(tt.after)
			got, event, paid := Account{Wallet: 100, Position: tt.position}.PayFunding(lighter.Funding{Time: at, LongPays: tt.longPays})
			if want := (Account{Wallet: tt.wallet, Position: tt.position}); got != want || paid != tt.paid {
				t.Errorf("got %+v, %v; want %+v, %v", got, paid, want, tt.paid)
			}
			var want FundingEvent
			if tt.paid {
				want = FundingEvent{At: at, OpenedAt: t0, LongPays: tt.longPays, Payment: tt.payment, Wallet: tt.wallet}
			}
			if event != want || math.Signbit(event.Payment) != (tt.payment < 0) {
				t.Errorf("event = %+v, want %+v", event, want)
			}
		})
	}
}
