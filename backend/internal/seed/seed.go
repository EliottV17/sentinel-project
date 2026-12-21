// Package seed creates the demo account, its monitors and the public status monitors.
// It ports the NestJS seed (sentinel-api/prisma/seed.ts, src/demo/demo-seed.ts and
// src/status/status-seed.ts) with the same validation, messages and transactions.
package seed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Default manifest paths, relative to the working directory like the NestJS seed.
const (
	defaultDemoManifestPath   = "../seed/demo-monitors.json"
	defaultStatusManifestPath = "../seed/status-monitors.json"
)

// DB is what the seed needs from the database: queries plus transactions
// (*pgxpool.Pool satisfies it).
type DB interface {
	store.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Seeder runs the status and demo seeds. Getenv supplies STATUS_OWNER_EMAIL,
// DEMO_USER_EMAIL and DEMO_USER_PASSWORD; Log receives the reconciliation messages
// (standard output when nil).
type Seeder struct {
	DB              DB
	Getenv          func(string) string
	DemoMaxMonitors int
	Log             func(string)
}

// Run seeds the database: the status monitors first (an empty manifest, which hides
// every public monitor, unless STATUS_OWNER_EMAIL is set), then the demo account and
// its monitors.
func Run(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, getenv func(string) string) error {
	return run(ctx, cfg, pool, getenv)
}

func run(ctx context.Context, cfg config.Config, db DB, getenv func(string) string) error {
	email, password := getenv("DEMO_USER_EMAIL"), getenv("DEMO_USER_PASSWORD")
	if email == "" || password == "" {
		return errors.New("DEMO_USER_EMAIL and DEMO_USER_PASSWORD must be configured")
	}
	var monitors []DemoMonitor
	if err := readManifest(manifestPath(getenv, "DEMO_MONITORS_MANIFEST_PATH", defaultDemoManifestPath), func(data []byte) error {
		return json.Unmarshal(data, &monitors)
	}); err != nil {
		return err
	}

	s := Seeder{DB: db, Getenv: getenv, DemoMaxMonitors: cfg.DemoMaxMonitors}
	var status any = []any{}
	if getenv("STATUS_OWNER_EMAIL") != "" {
		if err := readManifest(manifestPath(getenv, "STATUS_MONITORS_MANIFEST_PATH", defaultStatusManifestPath), func(data []byte) error {
			var err error
			status, err = ParseJSON(data)
			return err
		}); err != nil {
			return err
		}
	}
	if err := s.Status(ctx, status); err != nil {
		return err
	}
	return s.Demo(ctx, DemoManifest{User: DemoUser{Email: email, Password: password}, Monitors: monitors})
}

func manifestPath(getenv func(string) string, key, fallback string) string {
	if path := getenv(key); path != "" {
		return path
	}
	return fallback
}

func readManifest(path string, decode func([]byte) error) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve manifest %s: %w", path, err)
	}
	data, err := os.ReadFile(absolute)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	if err := decode(data); err != nil {
		return fmt.Errorf("parse manifest %s: %w", absolute, err)
	}
	return nil
}

// ParseJSON decodes one JSON value like JSON.parse, keeping numbers as json.Number.
func ParseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON value")
	}
	return value, nil
}

func (s Seeder) log(message string) {
	if s.Log != nil {
		s.Log(message)
		return
	}
	fmt.Println(message)
}

// inTx runs fn in one transaction, committed only when fn succeeds.
func (s Seeder) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(store.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
