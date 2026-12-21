//go:build e2e

// Shared harness for the API integration tests (go test -tags e2e ./internal/api/...).
// It needs DATABASE_URL pointing at a disposable database whose name contains "test"
// (e.g. sentinel_tests_db); load sentinel-api/test/e2e.env (or its successor) first.
// Tests using it must not run in parallel: they share and truncate one database. Run
// e2e packages one at a time (go test -p 1 -tags e2e ./...; the Makefile passes -p 1):
// database.Migrate serializes concurrent migrations with an advisory lock, but separate
// packages would still truncate each other's data.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/database"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	e2eMigrateOnce sync.Once
	e2eMigrateErr  error
)

// e2eDatabaseURL returns DATABASE_URL after refusing anything but a test database.
func e2eDatabaseURL(t *testing.T) string {
	t.Helper()
	raw := os.Getenv("DATABASE_URL")
	if raw == "" {
		t.Fatal("Refusing to run e2e tests: DATABASE_URL is not set. Point it at a disposable test database (e.g. sentinel_tests_db).")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal("Refusing to run e2e tests: DATABASE_URL is not a valid URL.")
	}
	name := strings.TrimPrefix(parsed.Path, "/")
	if !strings.Contains(name, "test") {
		t.Fatalf("Refusing to run e2e tests against database %q: DATABASE_URL must point at a disposable test database whose name contains \"test\" (e.g. sentinel_tests_db).", name)
	}
	return raw
}

// openTestPool migrates the test database (once per process) and opens a pool closed at
// test cleanup. A non-empty timeZone sets the session TimeZone.
func openTestPool(t *testing.T, timeZone string) *pgxpool.Pool {
	t.Helper()
	databaseURL := e2eDatabaseURL(t)
	e2eMigrateOnce.Do(func() { e2eMigrateErr = database.Migrate(context.Background(), databaseURL) })
	if e2eMigrateErr != nil {
		t.Fatalf("migrate: %v", e2eMigrateErr)
	}
	poolConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatalf("parse DATABASE_URL: %v", err)
	}
	if timeZone != "" {
		poolConfig.ConnConfig.RuntimeParams["timezone"] = timeZone
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// testAPI is one API instance (own rate limiter and status cache) on a real HTTP server.
type testAPI struct {
	cfg     config.Config
	pool    *pgxpool.Pool
	queries *store.Queries
	server  *Server
	http    *httptest.Server
}

// newTestAPI builds an API from the environment plus overrides, on a fresh pool.
func newTestAPI(t *testing.T, overrides map[string]string) *testAPI {
	t.Helper()
	return newTestAPIWithPool(t, openTestPool(t, ""), overrides)
}

func newTestAPIWithPool(t *testing.T, pool *pgxpool.Pool, overrides map[string]string) *testAPI {
	t.Helper()
	cfg, err := config.Load(func(key string) string {
		if value, ok := overrides[key]; ok {
			return value
		}
		return os.Getenv(key)
	})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	server := newServer(cfg, pool)
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	return &testAPI{cfg: cfg, pool: pool, queries: store.New(pool), server: server, http: httpServer}
}

// testResponse is a fully read HTTP response.
type testResponse struct {
	status int
	header http.Header
	body   []byte
}

// json decodes the body into any (objects map[string]any, numbers float64).
func (r testResponse) json(t *testing.T) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(r.body, &value); err != nil {
		t.Fatalf("response %q is not JSON: %v", r.body, err)
	}
	return value
}

func (r testResponse) object(t *testing.T) map[string]any {
	t.Helper()
	object, ok := r.json(t).(map[string]any)
	if !ok {
		t.Fatalf("response %s is not a JSON object", r.body)
	}
	return object
}

func (r testResponse) array(t *testing.T) []any {
	t.Helper()
	array, ok := r.json(t).([]any)
	if !ok {
		t.Fatalf("response %s is not a JSON array", r.body)
	}
	return array
}

// requestOptions tunes do: Token sets "Authorization: Bearer", Headers adds headers.
type requestOptions struct {
	Token   string
	Headers map[string]string
}

// do sends a request. body may be nil, a string (sent as JSON), url.Values (sent as a
// form) or any other value (marshaled to JSON).
func (a *testAPI) do(t *testing.T, method, path string, body any, opts ...requestOptions) testResponse {
	t.Helper()
	var reader io.Reader
	contentType := ""
	switch b := body.(type) {
	case nil:
	case string:
		reader, contentType = strings.NewReader(b), "application/json"
	case url.Values:
		reader, contentType = strings.NewReader(b.Encode()), "application/x-www-form-urlencoded"
	default:
		data, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader, contentType = bytes.NewReader(data), "application/json"
	}
	req, err := http.NewRequest(method, a.http.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, opt := range opts {
		if opt.Token != "" {
			req.Header.Set("Authorization", "Bearer "+opt.Token)
		}
		for k, v := range opt.Headers {
			req.Header.Set(k, v)
		}
	}
	resp, err := a.http.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return testResponse{status: resp.StatusCode, header: resp.Header, body: data}
}

// testUser describes a user inserted directly through the store.
type testUser struct {
	Name, LastName, Username, Email, PasswordHash string
	Inactive, Demo                                bool
}

// createUser inserts a user (password is stored as given) and applies the flags.
func (a *testAPI) createUser(t *testing.T, u testUser) store.User {
	t.Helper()
	ctx := context.Background()
	if u.Name == "" {
		u.Name = "Test"
	}
	if u.LastName == "" {
		u.LastName = "User"
	}
	if u.Username == "" {
		u.Username = strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, strings.ToLower(u.Email))
	}
	if u.PasswordHash == "" {
		u.PasswordHash = "not-a-valid-hash"
	}
	user, err := a.queries.CreateUser(ctx, store.CreateUserParams{
		Name: u.Name, LastName: u.LastName, Username: u.Username, Email: u.Email, Password: u.PasswordHash,
	})
	if err != nil {
		t.Fatalf("create user %s: %v", u.Email, err)
	}
	if u.Inactive || u.Demo {
		if _, err := a.pool.Exec(ctx, `UPDATE users SET is_active = $2, is_demo = $3 WHERE id = $1`,
			user.ID, !u.Inactive, u.Demo); err != nil {
			t.Fatalf("update user flags: %v", err)
		}
		user, err = a.queries.GetUserByEmail(ctx, u.Email)
		if err != nil {
			t.Fatalf("reload user: %v", err)
		}
	}
	return user
}

// token signs an access token for user like the login endpoint (demo users get is_demo).
func (a *testAPI) token(t *testing.T, user store.User) string {
	t.Helper()
	ttl := a.cfg.AccessTokenTTL
	if user.IsDemo {
		ttl = a.cfg.DemoAccessTokenTTL
	}
	token, err := auth.Sign(a.cfg.SecretKey, user.Email, user.IsDemo, ttl, time.Now())
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return token
}

// testMonitor describes a monitor inserted with raw SQL (every column settable).
type testMonitor struct {
	UserID        int32
	Name          string
	Target        string
	Frequency     int32
	State         string // default "Active"
	IsPublic      bool
	LastState     *string
	LastCheckedAt *time.Time // UTC
}

func (a *testAPI) insertMonitor(t *testing.T, m testMonitor) int32 {
	t.Helper()
	if m.Target == "" {
		m.Target = "https://example.com"
	}
	if m.Frequency == 0 {
		m.Frequency = 60
	}
	if m.State == "" {
		m.State = "Active"
	}
	var id int32
	err := a.pool.QueryRow(context.Background(), `
		INSERT INTO monitor (name, target, frequency, state, created_at, check_type, check_config,
			last_state, last_checked_at, consecutive_failures, user_id, is_public)
		VALUES ($1, $2, $3, $4, $5, 'http', '{}', $6, $7, 0, $8, $9) RETURNING id`,
		m.Name, m.Target, m.Frequency, m.State, time.Now().UTC(), m.LastState, m.LastCheckedAt, m.UserID, m.IsPublic,
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert monitor %s: %v", m.Name, err)
	}
	return id
}

// insertCheck stores a check_result with created_at as UTC wall time.
func (a *testAPI) insertCheck(t *testing.T, monitorID int32, state string, createdAt time.Time) int32 {
	t.Helper()
	var id int32
	err := a.pool.QueryRow(context.Background(),
		`INSERT INTO check_result (monitor_id, state, created_at) VALUES ($1, $2, $3) RETURNING id`,
		monitorID, state, createdAt.UTC()).Scan(&id)
	if err != nil {
		t.Fatalf("insert check: %v", err)
	}
	return id
}

// truncateTables empties every application table.
func (a *testAPI) truncateTables(t *testing.T) {
	t.Helper()
	if _, err := a.pool.Exec(context.Background(),
		`TRUNCATE alert, check_result, monitor, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }
