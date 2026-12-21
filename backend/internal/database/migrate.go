// Package database owns the Sentinel schema: embedded goose migrations and the SQL
// queries compiled by sqlc into internal/store.
package database

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrations embed.FS

// migrationLockKey is the pg_advisory_lock key that serializes concurrent migrations.
const migrationLockKey int64 = 0x53454e54494e454c // "SENTINEL"

// Migrate applies every pending migration to the database at databaseURL. Concurrent
// callers (several API containers, parallel test packages) serialize on a session-level
// advisory lock held on one connection for the whole goose Up.
func Migrate(ctx context.Context, databaseURL string) error {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	lockConn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer lockConn.Close()
	if _, err := lockConn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrationLockKey); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	// Unlock on the same session even if ctx is canceled; closing the session (db.Close)
	// would release it as well.
	defer func() {
		_, _ = lockConn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, migrationLockKey)
	}()

	dir, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, dir)
	if err != nil {
		return fmt.Errorf("load migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// Ensure the pgx database/sql driver is registered as "pgx".
var _ = stdlib.GetDefaultDriver
