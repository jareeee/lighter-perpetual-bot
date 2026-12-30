package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
)

var start = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)

// testURL returns the URL of an empty schema that lasts as long as the test.
// It is not read from DATABASE_URL, which may be the bot's own database.
func testURL(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL is not set in CI")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal("TEST_DATABASE_URL is not a URL")
	}
	schema := "test_" + strings.ToLower(rand.Text())
	admin := connect(t, base)
	exec(t, admin, "CREATE SCHEMA "+schema)
	t.Cleanup(func() { exec(t, admin, "DROP SCHEMA "+schema+" CASCADE") })
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	return u.String()
}

func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func open(t *testing.T, url string) *Store {
	t.Helper()
	s, err := Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	return s
}

// exec also runs in cleanups, after the test's own context has ended.
func exec(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// query returns a single value as text.
func query(t *testing.T, conn *pgx.Conn, sql string) string {
	t.Helper()
	var got string
	if err := conn.QueryRow(t.Context(), sql).Scan(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

const (
	tables  = "SELECT coalesce(string_agg(tablename, ' ' ORDER BY tablename), '') FROM pg_tables WHERE schemaname = current_schema()"
	applied = "SELECT string_agg(version || ' ' || applied_at, ', ' ORDER BY version) FROM schema_migrations"
)

func TestMigrationNames(t *testing.T) {
	for _, m := range []series{paperSeries, liveSeries} {
		names, err := fs.Glob(migrationFiles, m.dir+"/*.sql")
		if err != nil || len(names) == 0 {
			t.Fatalf("migrations = %v, %v", names, err)
		}
		for i, name := range names {
			if want := fmt.Sprintf("%s/%03d_", m.dir, i+1); !strings.HasPrefix(name, want) {
				t.Errorf("migration %d is %s, want %s*", i+1, name, want)
			}
		}
	}
}

func TestMigrateTwice(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	first := open(t, url)
	want := "accounts decisions equity_snapshots fills funding_events positions schema_migrations"
	if got := query(t, first.conn, tables); got != want {
		t.Errorf("tables = %s, want %s", got, want)
	}
	before := query(t, first.conn, applied)
	if after := query(t, open(t, url).conn, applied); after != before {
		t.Errorf("migrations after a second open = %s, want %s", after, before)
	}
}

func TestMigrateAtTheSameTime(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			s, err := Open(t.Context(), url)
			if err != nil {
				t.Error(err)
				return
			}
			_ = s.Close(t.Context())
		})
	}
	wg.Wait()
}

func TestMigrateFailure(t *testing.T) {
	t.Parallel()
	conn := connect(t, testURL(t))
	good, bad := "CREATE TABLE a ()", "CREATE TABLE b (); SELECT 1/0"
	if err := paperSeries.migrate(t.Context(), conn, []string{good, bad}); err == nil {
		t.Fatal("a broken migration gave no error")
	}
	if got := query(t, conn, tables); got != "a schema_migrations" {
		t.Errorf("tables after a broken second migration = %s", got)
	}
	if err := paperSeries.migrate(t.Context(), conn, []string{good, "CREATE TABLE b ()"}); err != nil {
		t.Errorf("after the fix: %v", err)
	}
}

func TestNewerDatabase(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	exec(t, open(t, url).conn, "INSERT INTO schema_migrations (version) VALUES (999)")
	if _, err := Open(t.Context(), url); err == nil || !strings.Contains(err.Error(), "version 999") {
		t.Errorf("Open = %v, want an error about version 999", err)
	}
}

func TestNewAccount(t *testing.T) {
	t.Parallel()
	url := testURL(t)
	s := open(t, url)
	for _, capital := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if _, err := s.Account(t.Context(), "a", 3, capital, start); err == nil {
			t.Errorf("capital %v was accepted", capital)
		}
	}
	capital := math.Nextafter(1000.1, 2000) // needs all 17 digits
	want := paper.State{Account: paper.Account{Wallet: capital}, CheckedTo: start}
	if _, err := s.Account(t.Context(), "a", 3, capital, start.Add(time.Microsecond)); err == nil {
		t.Error("a start that is not on the hour was accepted")
	}
	local := start.In(time.FixedZone("", 7*3600))
	if got, err := s.Account(t.Context(), "a", 3, capital, local); err != nil || got != want {
		t.Errorf("created %+v, %v; want %+v", got, err, want)
	}
	// Once it exists, neither the capital nor the time matters.
	for _, other := range []float64{5, math.NaN()} {
		if got, err := open(t, url).Account(t.Context(), "a", 3, other, start.Add(time.Minute)); err != nil || got != want {
			t.Errorf("reloaded %+v, %v; want %+v", got, err, want)
		}
	}
	if _, err := s.Account(t.Context(), "a", 4, capital, start); err == nil || !strings.Contains(err.Error(), "market 3, not 4") {
		t.Errorf("Account of another market = %v, want an error", err)
	}
	if got, err := s.Account(t.Context(), "b", 3, 7, start); err != nil || got.Wallet != 7 {
		t.Errorf("a second account = %+v, %v", got, err)
	}
}

func TestAccountWithPosition(t *testing.T) {
	t.Parallel()
	s := open(t, testURL(t))
	if _, err := s.Account(t.Context(), "a", 3, 1000, start); err != nil {
		t.Fatal(err)
	}
	opened, checked := start.Add(time.Hour+123456*time.Microsecond), start.Add(2*time.Hour)
	x := 0.1
	want := paper.State{
		Account:      paper.Account{Wallet: x + 0.2, Position: paper.Position{Direction: -1, Quantity: x * 3, Entry: 2000 + x, OpenedAt: opened}},
		CheckedTo:    checked,
		LastBoundary: opened,
	}
	exec(t, s.conn, "UPDATE accounts SET wallet = $1, checked_to = $2, last_boundary = $3", want.Wallet, checked, opened)
	exec(t, s.conn, "INSERT INTO positions VALUES ('a', $1, 1, 1, 1, $2, 'close')", start, opened)
	exec(t, s.conn, "INSERT INTO positions VALUES ('a', $1, -1, $2, $3)", opened, want.Position.Quantity, want.Position.Entry)
	if got, err := s.Account(t.Context(), "a", 3, 1000, start); err != nil || got != want {
		t.Errorf("Account = %+v, %v; want %+v", got, err, want)
	}
}

// constraintTest is a statement and the constraint that refuses it, empty if
// none does.
type constraintTest struct {
	name, sql, constraint string
}

// checkConstraints runs the statements in order, each on what the ones before
// it left.
func checkConstraints(t *testing.T, conn *pgx.Conn, tests []constraintTest) {
	t.Helper()
	for _, tt := range tests {
		_, err := conn.Exec(t.Context(), tt.sql)
		var refused *pgconn.PgError
		switch {
		case tt.constraint == "" && err != nil:
			t.Errorf("%s: %v", tt.name, err)
		case tt.constraint != "" && (!errors.As(err, &refused) || refused.ConstraintName != tt.constraint):
			t.Errorf("%s: error %v, want one from %s", tt.name, err, tt.constraint)
		}
	}
}

func TestConstraints(t *testing.T) {
	t.Parallel()
	s := open(t, testURL(t))
	if _, err := s.Account(t.Context(), "a", 3, 1000, start); err != nil {
		t.Fatal(err)
	}
	checkConstraints(t, s.conn, []constraintTest{
		{"closed position", "INSERT INTO positions VALUES ('a', '2026-01-01', 1, 1, 1, '2026-01-02', 'liquidation')", ""},
		{"open position", "INSERT INTO positions VALUES ('a', '2026-01-02', 1, 1, 1)", ""},
		{"second open position", "INSERT INTO positions VALUES ('a', '2026-01-03', 1, 1, 1)", "positions_one_open"},
		{"closed without an action", "UPDATE positions SET closed_at = '2026-01-04' WHERE closed_at IS NULL", "positions_closed_with_action"},
		{"flat position", "UPDATE positions SET direction = 0", "positions_direction_check"},
		{"no quantity", "UPDATE positions SET quantity = 0", "positions_quantity_check"},
		{"negative wallet", "UPDATE accounts SET wallet = -1", "accounts_wallet_check"},
		{"wallet is not a number", "UPDATE accounts SET wallet = 'NaN'", "accounts_wallet_check"},
		{"empty wallet", "UPDATE accounts SET wallet = 0", ""},
		{"fill", "INSERT INTO fills VALUES ('a', 'k', '2026-01-02', 'open', '2026-01-02', 1, 1, 1, -5, 0, 1)", ""},
		{"fill twice", "INSERT INTO fills SELECT * FROM fills", "fills_pkey"},
		{"fill of no position", "INSERT INTO fills VALUES ('a', 'l', '2025-01-01', 'open', '2026-01-02', 1, 1, 1, 0, 0, 1)", "fills_account_id_opened_at_fkey"},
		{"infinite loss", "UPDATE fills SET pnl = '-Infinity'", "fills_pnl_check"},
		{"funding", "INSERT INTO funding_events VALUES ('a', 'k', '2026-01-02', '2026-01-02', -1, -1, 1)", ""},
		{"funding twice", "INSERT INTO funding_events SELECT * FROM funding_events", "funding_events_pkey"},
		{"funding of no position", "UPDATE funding_events SET opened_at = '2025-01-01'", "funding_events_account_id_opened_at_fkey"},
		{"flat decision", "INSERT INTO decisions VALUES ('a', '2026-01-01', '" + sha + "', 0, NULL, 1, 1, now())", ""},
		{"no decision", "INSERT INTO decisions VALUES ('a', '2026-01-02', '" + sha + "', NULL, 'late', NULL, NULL, now())", ""},
		{"direction and reason", "UPDATE decisions SET direction = 1, reason = 'late'", "decisions_direction_or_reason"},
		{"neither direction nor reason", "UPDATE decisions SET direction = NULL, reason = NULL", "decisions_direction_or_reason"},
		{"snapshot", "INSERT INTO equity_snapshots VALUES ('a', '2026-01-01', 'hourly', 1, -1, 1)", ""},
		{"snapshot twice", "INSERT INTO equity_snapshots SELECT * FROM equity_snapshots", "equity_snapshots_pkey"},
	})
}

func TestErrorsHideSecrets(t *testing.T) {
	t.Parallel()
	// Port 1 refuses. The last URLs are what a password with an unescaped
	// "/" does: its parts become the port and the database name.
	for _, url := range []string{
		"",
		"postgres://someone:hunter@127.0.0.1:1/ledger",
		"postgres://someone:hunter@127.0.0.1:port/ledger",
		"postgres://someone:hun/ter@127.0.0.1:1/ledger",
		"postgres://127.0.0.1:1/hunter@example.invalid/ledger",
		"host=127.0.0.1 port=1 password = hunter",
		"hunter",
	} {
		_, err := Open(t.Context(), url)
		if err == nil {
			t.Errorf("Open(%q) worked", url)
			continue
		}
		for _, secret := range []string{"hun", "ter@", "someone", "127.0.0.1", "ledger"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("Open(%q) = %v, which shows %q", url, err, secret)
			}
		}
		// The errors of pgx hold the whole URL in their fields.
		var parse *pgconn.ParseConfigError
		var connect *pgconn.ConnectError
		if errors.As(err, &parse) || errors.As(err, &connect) {
			t.Errorf("Open(%q) wraps an error of pgx", url)
		}
	}
}

func TestErrorsHideCapital(t *testing.T) {
	t.Parallel()
	s := open(t, testURL(t))
	_, err := s.Account(t.Context(), "", 3, 12345, start) // an empty id is refused
	var refused *pgconn.PgError
	if err == nil || strings.Contains(err.Error(), "12345") || errors.As(err, &refused) {
		t.Errorf("Account = %v, want an error without the capital", err)
	}
}
