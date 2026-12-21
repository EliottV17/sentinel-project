package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Unit tests for the user handlers' paths that end before any database access.

func validUserBody() map[string]any {
	return map[string]any{
		"name": "John", "last_name": "Doe", "username": "johndoe1",
		"email": "john@example.com", "password": "Password123",
	}
}

func userBodyWith(changes map[string]any) string {
	body := validUserBody()
	for k, v := range changes {
		if v == nil {
			delete(body, k)
			continue
		}
		body[k] = v
	}
	data, _ := json.Marshal(body)
	return string(data)
}

func TestCreateUserValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"empty body", `{}`, []string{
			"name should not be empty", "name must be a string",
			"last_name should not be empty", "last_name must be a string",
			"Username must be alphanumeric",
			"username must be shorter than or equal to 20 characters",
			"username must be longer than or equal to 3 characters",
			"username must be a string",
			"email must be an email",
			"Password must contain both letters and numbers",
			"password must be longer than or equal to 8 characters",
			"password must be a string",
		}},
		{"e2e throttling body", `{"name":"Invalid","email":"invalid","username":"invalid","password":"bad"}`, []string{
			"last_name should not be empty", "last_name must be a string",
			"email must be an email",
			"Password must contain both letters and numbers",
			"password must be longer than or equal to 8 characters",
		}},
		{"only letters", userBodyWith(map[string]any{"password": "onlyletters"}),
			[]string{"Password must contain both letters and numbers"}},
		{"only digits", userBodyWith(map[string]any{"password": "12345678"}),
			[]string{"Password must contain both letters and numbers"}},
		{"line break", userBodyWith(map[string]any{"password": "Password123\n"}),
			[]string{"Password must contain both letters and numbers"}},
		{"non-ASCII digit", userBodyWith(map[string]any{"password": "Password١٢٣"}),
			[]string{"Password must contain both letters and numbers"}},
		{"short password", userBodyWith(map[string]any{"password": "abc1"}),
			[]string{"password must be longer than or equal to 8 characters"}},
		{"username symbols", userBodyWith(map[string]any{"username": "john_doe"}),
			[]string{"Username must be alphanumeric"}},
		{"username short", userBodyWith(map[string]any{"username": "ab"}),
			[]string{"username must be longer than or equal to 3 characters"}},
		{"username long", userBodyWith(map[string]any{"username": strings.Repeat("a", 21)}),
			[]string{"username must be shorter than or equal to 20 characters"}},
		{"bad email", userBodyWith(map[string]any{"email": "john@"}), []string{"email must be an email"}},
		{"phonenumber not string", userBodyWith(map[string]any{"phonenumber": 123}),
			[]string{"phonenumber must be a string"}},
		{"blank name", userBodyWith(map[string]any{"name": ""}), []string{"name should not be empty"}},
		{"unknown property", userBodyWith(map[string]any{"is_demo": true}),
			[]string{"property is_demo should not exist"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := unitServer(t, nil)
			rec := send(s.Handler(), "POST", "/api/v1/users", tc.body,
				map[string]string{"Content-Type": "application/json"})
			assertError(t, rec, 400, tc.want, "Bad Request")
		})
	}
}

func TestCreateUserFormValidation(t *testing.T) {
	s := unitServer(t, nil)
	rec := send(s.Handler(), "POST", "/api/v1/users/",
		"name=John&last_name=Doe&username=john&email=john%40example.com&password=onlyletters",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	assertError(t, rec, 400, []string{"Password must contain both letters and numbers"}, "Bad Request")
}

func TestDuplicateUserMessage(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&pgconn.PgError{Code: "23505", ConstraintName: "ix_users_email"}, "Email already registered"},
		{fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "23505", ConstraintName: "ix_users_username"}), "Username already taken"},
		{&pgconn.PgError{Code: "23502", ConstraintName: "ix_users_email"}, ""},
		{errors.New("connection reset"), ""},
	}
	for _, tc := range cases {
		if got := duplicateUserMessage(tc.err); got != tc.want {
			t.Errorf("duplicateUserMessage(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestMeReturnsUserResponse(t *testing.T) {
	s := unitServer(t, nil)
	created := time.Date(2026, 10, 1, 12, 0, 0, 123456000, time.UTC)
	user := store.User{
		ID: 7, Name: "John", LastName: "Doe", Username: "johndoe", Email: "john@example.com",
		Password: "secret-hash", CreatedAt: created, UpdatedAt: created.Add(time.Second), IsActive: true,
	}
	s.lookupUser = func(context.Context, string) (store.User, error) { return user, nil }
	token, err := auth.Sign(s.cfg.SecretKey, user.Email, false, time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rec := send(s.Handler(), "GET", "/api/v1/users/me", "", map[string]string{"Authorization": "Bearer " + token})
	want := `{"id":7,"name":"John","last_name":"Doe","username":"johndoe","email":"john@example.com",` +
		`"phonenumber":null,"status":"Active","is_active":true,"is_demo":false,` +
		`"created_at":"2026-10-01T12:00:00.123Z","updated_at":"2026-10-01T12:00:01.123Z"}`
	if rec.Code != 200 || rec.Body.String() != want {
		t.Fatalf("GET /users/me = %d %s, want 200 %s", rec.Code, rec.Body.String(), want)
	}

	phone, status := "123", "Paused"
	user.Phonenumber, user.Status, user.IsDemo = &phone, &status, true
	rec = send(s.Handler(), "GET", "/api/v1/users/me/", "", map[string]string{"Authorization": "Bearer " + token})
	body := decodeJSON(t, rec)
	if body["phonenumber"] != "123" || body["status"] != "Paused" || body["is_demo"] != true {
		t.Fatalf("GET /users/me/ = %s", rec.Body.String())
	}
	if _, leaked := body["password"]; leaked {
		t.Fatal("password leaked in the user response")
	}
}

func TestCreateUserAbandonedWhenRequestContextEndsBeforeHashing(t *testing.T) {
	s := unitServer(t, nil)
	var inserts int
	s.queries = store.New(fakeDB{t: t, row: func(_ context.Context, sql string) pgx.Row {
		if strings.Contains(sql, "INSERT") {
			inserts++
			return scanRow{err: errors.New("unexpected insert")}
		}
		return scanRow{err: pgx.ErrNoRows}
	}})
	logs := captureLog(t)
	rec := sendWithContext(cancelledContext(), s.Handler(), "POST", "/api/v1/users", userBodyWith(nil))
	assertError(t, rec, 503, "Request cancelled", "Service Unavailable")
	if inserts != 0 {
		t.Fatalf("abandoned registration inserted %d user(s), want none", inserts)
	}
	if logs.Len() != 0 {
		t.Fatalf("abandoned registration logged %q, want nothing", logs.String())
	}
}

func TestCreateUserAbandonedWhenLookupFailsWithRequestContext(t *testing.T) {
	s := unitServer(t, nil)
	s.queries = store.New(fakeDB{t: t, row: func(ctx context.Context, _ string) pgx.Row {
		return scanRow{err: fmt.Errorf("query: %w", ctx.Err())}
	}})
	logs := captureLog(t)
	rec := sendWithContext(cancelledContext(), s.Handler(), "POST", "/api/v1/users", userBodyWith(nil))
	assertError(t, rec, 503, "Request cancelled", "Service Unavailable")
	if logs.Len() != 0 {
		t.Fatalf("abandoned registration logged %q, want nothing", logs.String())
	}
}
