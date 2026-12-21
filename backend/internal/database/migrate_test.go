package database

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"testing"
)

// TestMigrateIsIdempotentAndCreatesBaseline needs TEST_DATABASE_URL pointing at the
// disposable loopback sentinel_tests_db; it is skipped otherwise.
func TestMigrateIsIdempotentAndCreatesBaseline(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Path != "/sentinel_tests_db" || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") {
		t.Fatalf("refusing unsafe TEST_DATABASE_URL; require loopback and database sentinel_tests_db")
	}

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
