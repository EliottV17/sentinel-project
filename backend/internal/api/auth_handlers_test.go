package api

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Unit tests for the auth handlers' paths that end before any database access.

func TestLoginValidation(t *testing.T) {
	jsonHeaders := map[string]string{"Content-Type": "application/json"}
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"empty body", `{}`, []string{
			"username should not be empty", "username must be a string",
			"password should not be empty", "password must be a string",
		}},
		{"empty strings", `{"username":"","password":""}`, []string{
			"username should not be empty", "password should not be empty",
		}},
		{"non-string values", `{"username":42,"password":true}`, []string{
			"username must be a string", "password must be a string",
		}},
		{"null values", `{"username":null,"password":null}`, []string{
			"username should not be empty", "username must be a string",
			"password should not be empty", "password must be a string",
		}},
		{"unknown property first", `{"email":"a@b.co","username":"u","password":"p"}`, []string{
			"property email should not exist",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := unitServer(t, nil)
			rec := send(s.Handler(), "POST", "/api/v1/auth/login", tc.body, jsonHeaders)
			assertError(t, rec, 400, tc.want, "Bad Request")
		})
	}
}

func TestLoginFormValidation(t *testing.T) {
	s := unitServer(t, nil)
	rec := send(s.Handler(), "POST", "/api/v1/auth/login", "username=&password=x",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	assertError(t, rec, 400, []string{"username should not be empty"}, "Bad Request")
}

func TestDemoLoginWithoutConfiguredEmail(t *testing.T) {
	s := unitServer(t, map[string]string{"DEMO_USER_EMAIL": ""})
	rec := send(s.Handler(), "POST", "/api/v1/auth/demo-login", `{"email":"someone@example.com"}`,
		map[string]string{"Content-Type": "application/json"})
	assertError(t, rec, 503, "Demo account is not configured", "Service Unavailable")
}

// fakeDB is a store.DBTX whose QueryRow answers from row; Exec and Query fail the test.
type fakeDB struct {
	t   *testing.T
	row func(ctx context.Context, sql string) pgx.Row
}

func (d fakeDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	d.t.Error("unexpected Exec")
	return pgconn.CommandTag{}, fmt.Errorf("unexpected Exec")
}

func (d fakeDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	d.t.Error("unexpected Query")
	return nil, fmt.Errorf("unexpected Query")
}

func (d fakeDB) QueryRow(ctx context.Context, sql string, _ ...any) pgx.Row {
	return d.row(ctx, sql)
}

// scanRow scans a users row (store.User column order) or returns err.
type scanRow struct {
	user store.User
	err  error
}

func (r scanRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	u := r.user
	values := []any{u.ID, u.Name, u.LastName, u.Username, u.Email, u.Password, u.Phonenumber,
		u.CreatedAt, u.UpdatedAt, u.Status, u.IsActive, u.IsDemo}
	for i, d := range dest {
		switch p := d.(type) {
		case *int32:
			*p = values[i].(int32)
		case *string:
			*p = values[i].(string)
		case **string:
			*p = values[i].(*string)
		case *bool:
			*p = values[i].(bool)
		}
	}
	return nil
}

// captureLog sends slog output to a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

// sendWithContext is send with a request context.
func sendWithContext(ctx context.Context, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func cancelledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func loginServer(t *testing.T, row func(ctx context.Context, sql string) pgx.Row) *Server {
	t.Helper()
	s := unitServer(t, nil)
	s.queries = store.New(fakeDB{t: t, row: row})
	return s
}

func TestLoginAbandonedWhenRequestContextEndsBeforePasswordCheck(t *testing.T) {
	hash, err := auth.HashPassword("Password123")
	if err != nil {
		t.Fatal(err)
	}
	user := store.User{ID: 1, Email: "john@example.com", Username: "johndoe", Password: hash, IsActive: true}
	s := loginServer(t, func(context.Context, string) pgx.Row { return scanRow{user: user} })
	body := `{"username":"john@example.com","password":"Password123"}`

	logs := captureLog(t)
	rec := sendWithContext(cancelledContext(), s.Handler(), "POST", "/api/v1/auth/login", body)
	assertError(t, rec, 503, "Request cancelled", "Service Unavailable")
	if logs.Len() != 0 {
		t.Fatalf("abandoned login logged %q, want nothing", logs.String())
	}

	// The same login with a live context still succeeds, and a wrong password is 401.
	rec = sendWithContext(context.Background(), s.Handler(), "POST", "/api/v1/auth/login", body)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"token_type":"bearer"`) {
		t.Fatalf("login = %d %s, want 200 with a bearer token", rec.Code, rec.Body.String())
	}
	rec = sendWithContext(context.Background(), s.Handler(), "POST", "/api/v1/auth/login",
		`{"username":"john@example.com","password":"Password124"}`)
	assertError(t, rec, 401, "Incorrect username or password", "Unauthorized")
}

// A request deadline (for example a timeout middleware) is a server-side failure, not a
// client that went away: it must stay a logged 500 so slow databases remain visible.
func TestLoginLookupDeadlineIsLoggedInternalError(t *testing.T) {
	s := loginServer(t, func(ctx context.Context, _ string) pgx.Row {
		return scanRow{err: fmt.Errorf("query: %w", ctx.Err())}
	})
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	logs := captureLog(t)
	rec := sendWithContext(ctx, s.Handler(), "POST", "/api/v1/auth/login",
		`{"username":"john@example.com","password":"Password123"}`)
	if rec.Code != 500 {
		t.Fatalf("status = %d %s, want 500", rec.Code, rec.Body.String())
	}
	if logs.Len() == 0 {
		t.Fatalf("deadline exceeded was not logged")
	}
}

func TestLoginAbandonedWhenLookupFailsWithRequestContext(t *testing.T) {
	s := loginServer(t, func(ctx context.Context, _ string) pgx.Row {
		return scanRow{err: fmt.Errorf("query: %w", ctx.Err())}
	})
	logs := captureLog(t)
	rec := sendWithContext(cancelledContext(), s.Handler(), "POST", "/api/v1/auth/login",
		`{"username":"john@example.com","password":"Password123"}`)
	assertError(t, rec, 503, "Request cancelled", "Service Unavailable")
	if logs.Len() != 0 {
		t.Fatalf("abandoned login logged %q, want nothing", logs.String())
	}
}

func TestLoginLookupFailureIsStillALoggedInternalError(t *testing.T) {
	s := loginServer(t, func(context.Context, string) pgx.Row {
		return scanRow{err: fmt.Errorf("connection reset")}
	})
	logs := captureLog(t)
	rec := sendWithContext(context.Background(), s.Handler(), "POST", "/api/v1/auth/login",
		`{"username":"john@example.com","password":"Password123"}`)
	if rec.Code != 500 || rec.Body.String() != `{"statusCode":500,"message":"Internal server error"}` {
		t.Fatalf("login = %d %s, want the generic 500", rec.Code, rec.Body.String())
	}
	if !strings.Contains(logs.String(), "connection reset") {
		t.Fatalf("log = %q, want the failure logged", logs.String())
	}
}
