package store

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/*.sql migrations/live/*.sql
var migrationFiles embed.FS

// series is a list of migrations with a version of its own.
type series struct {
	dir      string
	versions string // the table that holds the version
}

// Paper and live share a database, but not a version: Open refuses a newer
// database, so a new table for one would lock out the other's older binary.
var (
	paperSeries = series{dir: "migrations", versions: "schema_migrations"}
	liveSeries  = series{dir: "migrations/live", versions: "live_migrations"}
)

// migrationLock is the advisory lock held while migrating. The number means
// nothing, but every version of the bot must use the same one.
const migrationLock int64 = 7165248301934

// files returns the SQL files in order. The first one is version 1; a
// test checks that the numbers in the file names agree.
func (m series) files() ([]string, error) {
	names, err := fs.Glob(migrationFiles, m.dir+"/*.sql")
	if err != nil {
		return nil, err
	}
	var all []string
	for _, name := range names {
		sql, err := migrationFiles.ReadFile(name)
		if err != nil {
			return nil, err
		}
		all = append(all, string(sql))
	}
	return all, nil
}

// migrate brings the database to the version of the last migration.
func (m series) migrate(ctx context.Context, conn *pgx.Conn, all []string) error {
	for i, sql := range all {
		if err := m.migrateTo(ctx, conn, i+1, len(all), sql); err != nil {
			return fmt.Errorf("store: migration %d: %w", i+1, err)
		}
	}
	return nil
}

// migrateTo applies one migration unless the database already has it.
func (m series) migrateTo(ctx context.Context, conn *pgx.Conn, version, newest int, sql string) error {
	// Read committed, whatever the server's default is: the version must be
	// read as it is once the lock is ours, not as it was before the wait.
	return pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// The lock comes first because even CREATE TABLE IF NOT EXISTS can
		// fail when two processes run it at once.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+m.versions+` (
			version    integer PRIMARY KEY,
			applied_at timestamptz NOT NULL DEFAULT now()
		)`); err != nil {
			return err
		}
		var current int
		if err := tx.QueryRow(ctx, "SELECT coalesce(max(version), 0) FROM "+m.versions).Scan(&current); err != nil {
			return err
		}
		if current > newest {
			return fmt.Errorf("the database is at version %d, but this bot only knows %d: use a newer bot", current, newest)
		}
		if current >= version {
			return nil
		}
		// Without arguments pgx sends the file as it is, so it can hold
		// many statements.
		if _, err := tx.Exec(ctx, sql); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO "+m.versions+" (version) VALUES ($1)", version)
		return err
	})
}
