package database

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// testDatabaseURL returns TEST_DATABASE_URL, which must point at a disposable loopback
// database whose name contains "test" (e.g. sentinel_tests_db); the test is skipped when
// it is unset.
func testDatabaseURL(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	u, err := url.Parse(dsn)
	if err != nil || !strings.Contains(strings.TrimPrefix(u.Path, "/"), "test") ||
		(u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		t.Fatalf("refusing unsafe TEST_DATABASE_URL; require loopback and a database name containing \"test\"")
	}
	return dsn
}

// TestMigrateWaitsForTheMigrationLock holds the advisory lock on another session and
// checks that Migrate blocks until it is released.
func TestMigrateWaitsForTheMigrationLock(t *testing.T) {
	dsn := testDatabaseURL(t)
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrationLockKey); err != nil {
		t.Fatalf("lock: %v", err)
	}
	locked := true
	defer func() {
		if locked {
			_, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, migrationLockKey)
		}
	}()

	done := make(chan error, 1)
	go func() { done <- Migrate(ctx, dsn) }()
	select {
	case err := <-done:
		t.Fatalf("Migrate finished while another session held the migration lock (err = %v)", err)
	case <-time.After(500 * time.Millisecond):
	}

	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, migrationLockKey); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Migrate after unlock: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Migrate did not finish after the lock was released")
	}
}

// TestMigrateIsIdempotentAndCreatesBaseline needs TEST_DATABASE_URL (see testDatabaseURL).
func TestMigrateIsIdempotentAndCreatesBaseline(t *testing.T) {
	dsn := testDatabaseURL(t)
	ctx := context.Background()
	for run := 1; run <= 2; run++ {
		if err := Migrate(ctx, dsn); err != nil {
			t.Fatalf("migrate run %d: %v", run, err)
		}
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	count := func(query string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}
	if n := count(`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'
		AND table_name IN ('users', 'monitor', 'check_result', 'alert')`); n != 4 {
		t.Fatalf("tables = %d, want 4", n)
	}
	if n := count(`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'
		AND table_name = 'alembic_version'`); n != 0 {
		t.Fatalf("alembic_version must not exist")
	}
	if n := count(`SELECT count(*) FROM pg_indexes WHERE schemaname = 'public' AND indexname IN (
		'ix_users_username', 'ix_users_email', 'ix_users_last_name', 'ix_users_name', 'ix_monitor_name',
		'uq_monitor_user_seed_key', 'ix_check_result_monitor_id_created_at', 'ix_check_result_created_at',
		'ix_alert_created_at')`); n != 9 {
		t.Fatalf("indexes = %d, want 9", n)
	}

	for constraint, want := range map[string]string{
		"monitor_user_id_fkey":         "a", // NO ACTION
		"check_result_monitor_id_fkey": "c", // CASCADE
		"alert_monitor_id_fkey":        "c",
	} {
		var got string
		if err := db.QueryRowContext(ctx, `SELECT confdeltype FROM pg_constraint WHERE conname = $1`, constraint).Scan(&got); err != nil || got != want {
			t.Fatalf("%s ON DELETE = %q (want %q), err = %v", constraint, got, want, err)
		}
	}
}
