package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func openLive(t *testing.T, url string) *Live {
	t.Helper()
	l, err := OpenLive(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close(context.Background()) })
	return l
}

// A bot paper that runs from an older binary must still be able to open the
// database after a new version of the live tables, and the other way round.
func TestLiveHasItsOwnVersion(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	l := openLive(t, url)
	want := "live_accounts live_controls live_decisions live_equity live_fills live_halts live_intents live_migrations"
	if got := query(t, l.conn, tables); got != want {
		t.Errorf("tables = %s, want %s", got, want)
	}
	openLive(t, url) // a second time
	exec(t, l.conn, "INSERT INTO live_migrations (version) VALUES (999)")
	s := open(t, url)
	if _, err := OpenLive(t.Context(), url); err == nil || !strings.Contains(err.Error(), "version 999") {
		t.Errorf("OpenLive = %v, want an error about version 999", err)
	}
	exec(t, s.conn, "DELETE FROM live_migrations WHERE version = 999")
	exec(t, s.conn, "INSERT INTO schema_migrations (version) VALUES (999)")
	openLive(t, url)
}

func TestLiveConstraints(t *testing.T) {
	t.Parallel()
	l := openLive(t, testURL(t))
	const (
		signed   = ", 3, 7, 'h1', '2026-01-01 04:01', '2026-01-01 04:00')"
		unsigned = ", NULL, NULL, NULL, NULL, '2026-01-01 04:00')"
		b        = "'2026-01-01 04:00'"
	)
	// Columns: account, client order id, mode, purpose, boundary, attempt,
	// position, buy, size, price, reduce-only; then key, nonce, hash, expiry
	// and creation.
	checkConstraints(t, l.conn, []constraintTest{
		{"shadow account", "INSERT INTO live_accounts VALUES ('s', 'shadow', 0, 4, 2, 1000, now())", ""},
		{"testnet account", "INSERT INTO live_accounts VALUES ('t', 'testnet', 0, 4, 2, NULL, now())", ""},
		{"shadow without equity", "INSERT INTO live_accounts VALUES ('x', 'shadow', 0, 4, 2, NULL, now())", "live_accounts_virtual"},
		{"mainnet with a virtual equity", "INSERT INTO live_accounts VALUES ('x', 'mainnet', 0, 4, 2, 1000, now())", "live_accounts_virtual"},
		{"unknown mode", "INSERT INTO live_accounts VALUES ('x', 'live', 0, 4, 2, NULL, now())", "live_accounts_mode_check"},

		{"decision", "INSERT INTO live_decisions VALUES ('t', " + b + ", '" + sha + "', 1, NULL, 99, 100, now())", ""},
		{"no decision", "INSERT INTO live_decisions VALUES ('t', '2026-01-01 16:00', '" + sha + "', NULL, 'missed', NULL, NULL, now())", ""},
		{"direction without a price", "UPDATE live_decisions SET price = NULL WHERE direction = 1", "live_decisions_price"},
		{"direction and reason", "UPDATE live_decisions SET reason = 'missed'  WHERE direction = 1", "live_decisions_direction_or_reason"},
		{"target", "UPDATE live_decisions SET equity = 1000, target = 100 WHERE direction = 1", ""},
		{"target without equity", "UPDATE live_decisions SET equity = NULL WHERE direction = 1", "live_decisions_target"},
		{"target against the direction", "UPDATE live_decisions SET target = -100 WHERE direction = 1", "live_decisions_target"},
		{"target without a direction", "UPDATE live_decisions SET equity = 1000, target = 0 WHERE direction IS NULL", "live_decisions_target"},
		{"reason with a target", "UPDATE live_decisions SET target_reason = 'too_small' WHERE direction = 1", "live_decisions_target_reason"},
		{"flat target with a reason", "UPDATE live_decisions SET target = 0, target_reason = 'too_small' WHERE direction = 1", ""},

		{"order", "INSERT INTO live_intents VALUES ('t', 1, 'testnet', 'boundary', " + b + ", 1, 0, true, 100, 10100, false" + signed, ""},
		{"second open order", "INSERT INTO live_intents VALUES ('t', 2, 'testnet', 'boundary', " + b + ", 2, 0, true, 100, 10100, false, 3, 8, 'h2', now(), now())", "live_intents_one_open"},
		{"outcome without a time", "UPDATE live_intents SET outcome = 'expired'", "live_intents_settled"},
		{"expired", "UPDATE live_intents SET outcome = 'expired', settled_at = now()", ""},
		{"same client order id", "INSERT INTO live_intents VALUES ('t', 1, 'testnet', 'boundary', " + b + ", 2, 0, true, 100, 10100, false, 3, 7, 'h2', now(), now())", "live_intents_pkey"},
		{"same attempt", "INSERT INTO live_intents VALUES ('t', 2, 'testnet', 'boundary', " + b + ", 1, 0, true, 100, 10100, false, 3, 7, 'h2', now(), now())", "live_intents_account_id_boundary_attempt_key"},
		{"same hash", "INSERT INTO live_intents VALUES ('t', 2, 'testnet', 'boundary', " + b + ", 2, 0, true, 100, 10100, false, 3, 7, 'h1', now(), now())", "live_intents_account_id_tx_hash_key"},
		{"the nonce that the expired order left", "INSERT INTO live_intents VALUES ('t', 2, 'testnet', 'boundary', " + b + ", 2, 0, true, 100, 10100, false, 3, 7, 'h2', now(), now())", ""},
		{"executed", "UPDATE live_intents SET outcome = 'executed', settled_at = now() WHERE client_order_id = 2", ""},
		{"a nonce that was used", "INSERT INTO live_intents VALUES ('t', 3, 'testnet', 'kill', NULL, 1, 100, false, 100, 9900, true, 3, 7, 'h3', now(), now())", "live_intents_nonce"},
		{"unsigned outside shadow", "INSERT INTO live_intents VALUES ('t', 3, 'testnet', 'kill', NULL, 1, 100, false, 100, 9900, true" + unsigned, "live_intents_signed"},
		{"signed in shadow", "INSERT INTO live_intents VALUES ('s', 1, 'shadow', 'kill', NULL, 1, 100, false, 100, 9900, true" + signed, "live_intents_signed"},
		{"mode of another account", "INSERT INTO live_intents VALUES ('t', 3, 'shadow', 'kill', NULL, 1, 100, false, 100, 9900, true" + unsigned, "live_intents_account_id_mode_fkey"},
		{"unsigned in shadow", "INSERT INTO live_intents VALUES ('s', 1, 'shadow', 'kill', NULL, 1, 100, false, 100, 9900, true" + unsigned, ""},
		{"boundary that has no decision", "INSERT INTO live_intents VALUES ('t', 3, 'testnet', 'boundary', '2026-01-02', 1, 0, true, 100, 10100, false, 3, 8, 'h3', now(), now())", "live_intents_account_id_boundary_fkey"},
		{"boundary order without a boundary", "UPDATE live_intents SET boundary = NULL WHERE client_order_id = 2", "live_intents_boundary"},
		{"close that opens", "UPDATE live_intents SET position = 0, reduce_only = false WHERE account_id = 's'", "live_intents_only_closes"},
		{"close that flips", "UPDATE live_intents SET size = 101 WHERE account_id = 's'", "live_intents_reduce"},
		{"order against the position that is not reduce-only", "UPDATE live_intents SET position = -100 WHERE client_order_id = 2", "live_intents_reduce"},
		{"reduce-only order that grows", "UPDATE live_intents SET position = 100, reduce_only = true WHERE client_order_id = 2", "live_intents_reduce"},

		{"fill", "INSERT INTO live_fills VALUES ('t', 11, 2, now(), 60, 10050, 0)", ""},
		{"another fill of the order", "INSERT INTO live_fills VALUES ('t', 12, 2, now(), 40, 10060, 0)", ""},
		{"fill twice", "INSERT INTO live_fills VALUES ('t', 11, 2, now(), 60, 10050, 0)", "live_fills_pkey"},
		{"fill of no order", "INSERT INTO live_fills VALUES ('t', 13, 9, now(), 60, 10050, 0)", "live_fills_account_id_client_order_id_fkey"},
		{"equity", "INSERT INTO live_equity VALUES ('t', '2026-01-01', 1000, -100)", ""},
		{"equity twice", "INSERT INTO live_equity VALUES ('t', '2026-01-01', 1000, -100)", "live_equity_pkey"},
		{"halt", "INSERT INTO live_halts VALUES ('t', '2026-01-01', 'low_equity')", ""},
		{"second open halt", "INSERT INTO live_halts VALUES ('t', '2026-01-02', 'low_equity')", "live_halts_one_open"},
		{"end of the halt", "UPDATE live_halts SET ended_at = '2026-01-03'", ""},
		{"halt after that", "INSERT INTO live_halts VALUES ('t', '2026-01-04', 'low_equity')", ""},
		{"control", "INSERT INTO live_controls (account_id, command) VALUES ('t', 'close')", ""},
		{"unknown control", "INSERT INTO live_controls (account_id, command) VALUES ('t', 'stop')", "live_controls_command_check"},
	})
}

var shadow = LiveAccount{ID: "s", Mode: "shadow", MarketID: 7, SizeDecimals: 4, PriceDecimals: 2, InitialEquity: 1000, CreatedAt: start}

func TestLiveAccount(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	l := openLive(t, url)
	if got, err := l.Account(t.Context(), shadow); err != nil || got != shadow {
		t.Fatalf("a new account = %+v, %v; want %+v", got, err, shadow)
	}
	later := shadow
	later.InitialEquity, later.CreatedAt = 5, start.Add(time.Hour)
	if got, err := l.Account(t.Context(), later); err != nil || got != shadow {
		t.Errorf("the account later = %+v, %v; want %+v", got, err, shadow)
	}
	for name, edit := range map[string]func(*LiveAccount){
		"mode":           func(a *LiveAccount) { a.Mode, a.InitialEquity = "testnet", 0 },
		"market":         func(a *LiveAccount) { a.MarketID = 8 },
		"size decimals":  func(a *LiveAccount) { a.SizeDecimals = 3 },
		"price decimals": func(a *LiveAccount) { a.PriceDecimals = 3 },
	} {
		a := shadow
		edit(&a)
		if got, err := l.Account(t.Context(), a); err == nil {
			t.Errorf("another %s = %+v, want an error", name, got)
		}
	}
	// The lock of a paper account with the same name is another one.
	if err := errors.Join(l.Lock(t.Context(), "s"), open(t, url).Lock(t.Context(), "s")); err != nil {
		t.Error(err)
	}
	if err := openLive(t, url).Lock(t.Context(), "s"); !errors.Is(err, ErrLocked) {
		t.Errorf("a second lock = %v, want ErrLocked", err)
	}
}
