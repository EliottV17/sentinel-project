//go:build e2e

// Port of sentinel-api/test/auth-users.e2e-spec.ts (auth part) and the login/demo-login
// assertions of status-seed.e2e-spec.ts.
package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/seed"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
)

// demoCredentials returns DEMO_USER_EMAIL and DEMO_USER_PASSWORD (from e2e.env).
func demoCredentials(t *testing.T) (string, string) {
	t.Helper()
	email, password := os.Getenv("DEMO_USER_EMAIL"), os.Getenv("DEMO_USER_PASSWORD")
	if email == "" || password == "" {
		t.Fatal("DEMO_USER_EMAIL and DEMO_USER_PASSWORD must be set (load sentinel-api/test/e2e.env)")
	}
	return email, password
}

// seedDemoAccount upserts the configured demo account through the demo seed.
func seedDemoAccount(t *testing.T, a *testAPI) store.User {
	t.Helper()
	email, password := demoCredentials(t)
	s := seed.Seeder{DB: a.pool, Getenv: os.Getenv, DemoMaxMonitors: a.cfg.DemoMaxMonitors}
	if err := s.Demo(context.Background(), seed.DemoManifest{User: seed.DemoUser{Email: email, Password: password}}); err != nil {
		t.Fatalf("seed demo account: %v", err)
	}
	user, err := a.queries.GetUserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("load demo account: %v", err)
	}
	return user
}

// hashed returns an argon2id hash of password.
func hashed(t *testing.T, password string) string {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	return hash
}

// jwtPayload decodes the claims of a token without verifying it, like the NestJS specs.
func jwtPayload(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token %q is not a JWT", token)
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("payload %s: %v", data, err)
	}
	return payload
}

// tokenFrom checks a 200 {"access_token","token_type":"bearer"} body and returns the token.
func tokenFrom(t *testing.T, resp testResponse) string {
	t.Helper()
	if resp.status != 200 {
		t.Fatalf("login = %d %s, want 200", resp.status, resp.body)
	}
	body := resp.object(t)
	token, _ := body["access_token"].(string)
	if token == "" || body["token_type"] != "bearer" || len(body) != 2 {
		t.Fatalf("login body = %s, want {access_token, token_type: bearer}", resp.body)
	}
	return token
}

func wantResponse(t *testing.T, resp testResponse, status int, body string) {
	t.Helper()
	if resp.status != status || string(resp.body) != body {
		t.Fatalf("response = %d %s, want %d %s", resp.status, resp.body, status, body)
	}
}

func forwardedFor(ip string) requestOptions {
	return requestOptions{Headers: map[string]string{"X-Forwarded-For": ip}}
}

func demoTokenTTLSeconds(t *testing.T) float64 {
	t.Helper()
	minutes, err := strconv.Atoi(os.Getenv("DEMO_ACCESS_TOKEN_EXPIRE_MINUTES"))
	if err != nil || minutes <= 0 {
		minutes = 15
	}
	return float64(minutes * 60)
}

const incorrectCredentials = `{"statusCode":401,"message":"Incorrect username or password","error":"Unauthorized"}`

func TestE2EAuthLoginWithJSONAndForm(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	email, username, password := "e2e_test_login@sentinel.com", "user1700000000", "Password123"
	created := a.do(t, "POST", "/api/v1/users", map[string]any{
		"name": "John", "last_name": "Doe", "username": username, "email": email, "password": password,
	})
	if created.status != 201 {
		t.Fatalf("register = %d %s", created.status, created.body)
	}

	wantResponse(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": email, "password": "WrongPassword123"}),
		401, incorrectCredentials)

	token := tokenFrom(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": email, "password": password}))
	payload := jwtPayload(t, token)
	if payload["sub"] != email {
		t.Fatalf("sub = %v, want %s", payload["sub"], email)
	}
	if _, demo := payload["is_demo"]; demo {
		t.Fatalf("ordinary token carries is_demo: %v", payload)
	}
	if ttl := payload["exp"].(float64) - payload["iat"].(float64); ttl != a.cfg.AccessTokenTTL.Seconds() {
		t.Fatalf("exp - iat = %v, want %v", ttl, a.cfg.AccessTokenTTL.Seconds())
	}

	// OAuth2-style form body, logging in by username.
	formToken := tokenFrom(t, a.do(t, "POST", "/api/v1/auth/login/",
		url.Values{"username": {username}, "password": {password}}))
	if jwtPayload(t, formToken)["sub"] != email {
		t.Fatal("form login by username did not issue a token for the account email")
	}

	me := a.do(t, "GET", "/api/v1/users/me", nil, requestOptions{Token: token})
	if me.status != 200 || me.object(t)["email"] != email || me.object(t)["username"] != username {
		t.Fatalf("users/me = %d %s", me.status, me.body)
	}

	wantResponse(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": "nobody@sentinel.com", "password": password}),
		401, incorrectCredentials)
	wantResponse(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": email}),
		400, `{"statusCode":400,"message":["password should not be empty","password must be a string"],"error":"Bad Request"}`)
}

func TestE2EAuthLoginTriesEmailBeforeUsername(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	a.createUser(t, testUser{Email: "first@example.com", Username: "first", PasswordHash: hashed(t, "FirstPassword1")})
	a.createUser(t, testUser{Email: "second@example.com", Username: "first@example.com", PasswordHash: hashed(t, "SecondPassword2")})

	token := tokenFrom(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": "first@example.com", "password": "FirstPassword1"}))
	if sub := jwtPayload(t, token)["sub"]; sub != "first@example.com" {
		t.Fatalf("sub = %v, want first@example.com", sub)
	}
	// The email match wins; the username of the second account is never tried.
	wantResponse(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": "first@example.com", "password": "SecondPassword2"}),
		401, incorrectCredentials)
}

func TestE2EAuthLoginRejectsMalformedHashAndIgnoresIsActive(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	a.createUser(t, testUser{Email: "malformed@example.com", PasswordHash: "not-a-valid-hash"})
	wantResponse(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": "malformed@example.com", "password": "not-a-valid-hash"}),
		401, incorrectCredentials)

	a.createUser(t, testUser{Email: "inactive@example.com", PasswordHash: hashed(t, "Password123"), Inactive: true})
	tokenFrom(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": "inactive@example.com", "password": "Password123"}))

	// A hash produced by node argon2 (sentinel-api) logs in.
	a.createUser(t, testUser{Email: "node@example.com",
		PasswordHash: "$argon2id$v=19$m=65536,t=3,p=4$fp4DW5yWy3LFRMYgZpdZRw$JknlfAVnl7n/9B9itq3z0HGAv5ltzYJcqKOhdhjb5h8"})
	tokenFrom(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": "node@example.com", "password": "DemoPassword123!"}))
}

func TestE2EAuthOrdinaryLoginMarksDemoAccountToken(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	seedDemoAccount(t, a)
	email, password := demoCredentials(t)

	token := tokenFrom(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": email, "password": password}))
	payload := jwtPayload(t, token)
	if payload["sub"] != email || payload["is_demo"] != true {
		t.Fatalf("payload = %v, want sub %s and is_demo true", payload, email)
	}
	if ttl := payload["exp"].(float64) - payload["iat"].(float64); ttl != demoTokenTTLSeconds(t) {
		t.Fatalf("exp - iat = %v, want DEMO_ACCESS_TOKEN_EXPIRE_MINUTES*60 = %v", ttl, demoTokenTTLSeconds(t))
	}
}

func TestE2EAuthDemoLoginSelectsConfiguredAccount(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	seedDemoAccount(t, a)
	email, _ := demoCredentials(t)

	token := tokenFrom(t, a.do(t, "POST", "/api/v1/auth/demo-login",
		map[string]any{"email": "e2e_test_caller@sentinel.com"}, forwardedFor("198.51.100.20")))
	payload := jwtPayload(t, token)
	if payload["sub"] != email || payload["is_demo"] != true {
		t.Fatalf("payload = %v, want sub %s and is_demo true", payload, email)
	}
	if ttl := payload["exp"].(float64) - payload["iat"].(float64); ttl != demoTokenTTLSeconds(t) {
		t.Fatalf("exp - iat = %v, want %v", ttl, demoTokenTTLSeconds(t))
	}

	// GET /users/me returns the database-backed demo identity.
	token = tokenFrom(t, a.do(t, "POST", "/api/v1/auth/demo-login/", nil, forwardedFor("198.51.100.21")))
	me := a.do(t, "GET", "/api/v1/users/me", nil, requestOptions{Token: token})
	if me.status != 200 || me.object(t)["is_demo"] != true || me.object(t)["email"] != email {
		t.Fatalf("users/me = %d %s", me.status, me.body)
	}
}

func countUsers(t *testing.T, a *testAPI) int {
	t.Helper()
	var n int
	if err := a.pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
		t.Fatalf("count users: %v", err)
	}
	return n
}

func TestE2EAuthDemoLoginUnavailableWithoutCreatingUsers(t *testing.T) {
	base := newTestAPI(t, nil)
	base.truncateTables(t)
	seedDemoAccount(t, base)
	before := countUsers(t, base)
	unavailable := `{"statusCode":503,"message":"Configured demo account is unavailable","error":"Service Unavailable"}`

	missing := newTestAPIWithPool(t, base.pool, map[string]string{"DEMO_USER_EMAIL": "missing-demo-e2e@sentinel.com"})
	wantResponse(t, missing.do(t, "POST", "/api/v1/auth/demo-login", map[string]any{}), 503, unavailable)
	if _, err := base.queries.GetUserByEmail(context.Background(), "missing-demo-e2e@sentinel.com"); err == nil {
		t.Fatal("demo-login created the missing demo account")
	}

	unset := newTestAPIWithPool(t, base.pool, map[string]string{"DEMO_USER_EMAIL": ""})
	wantResponse(t, unset.do(t, "POST", "/api/v1/auth/demo-login", map[string]any{}),
		503, `{"statusCode":503,"message":"Demo account is not configured","error":"Service Unavailable"}`)

	base.createUser(t, testUser{Email: "not-demo@sentinel.com"})
	notDemo := newTestAPIWithPool(t, base.pool, map[string]string{"DEMO_USER_EMAIL": "not-demo@sentinel.com"})
	wantResponse(t, notDemo.do(t, "POST", "/api/v1/auth/demo-login", nil), 503, unavailable)

	base.createUser(t, testUser{Email: "inactive-demo@sentinel.com", Demo: true, Inactive: true})
	inactive := newTestAPIWithPool(t, base.pool, map[string]string{"DEMO_USER_EMAIL": "inactive-demo@sentinel.com"})
	wantResponse(t, inactive.do(t, "POST", "/api/v1/auth/demo-login", nil), 503, unavailable)

	if after := countUsers(t, base); after != before+2 {
		t.Fatalf("users = %d, want %d (only the two fixtures added)", after, before+2)
	}
}

func TestE2EAuthDemoUserMutationAttemptsChangeNothing(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	seedDemoAccount(t, a)
	token := tokenFrom(t, a.do(t, "POST", "/api/v1/auth/demo-login", map[string]any{}))
	me := a.do(t, "GET", "/api/v1/users/me", nil, requestOptions{Token: token}).object(t)
	email := me["email"].(string)
	before, err := a.queries.GetUserByEmail(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	opts := requestOptions{Token: token}
	attempts := []testResponse{
		a.do(t, "PATCH", "/api/v1/users/password", map[string]any{"password": "ChangedPassword123"}, opts),
		a.do(t, "PATCH", "/api/v1/users/email", map[string]any{"email": "changed@sentinel.com"}, opts),
		a.do(t, "DELETE", fmt.Sprintf("/api/v1/users/%v", me["id"]), nil, opts),
	}
	for _, resp := range attempts {
		if resp.status != 403 && resp.status != 404 {
			t.Fatalf("mutation attempt = %d %s, want 403 or 404", resp.status, resp.body)
		}
	}
	after, err := a.queries.GetUserByEmail(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("demo account changed: %+v -> %+v", before, after)
	}
}

func TestE2EAuthRateLimits(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	seedDemoAccount(t, a)
	throttled := `{"statusCode":429,"message":"ThrottlerException: Too Many Requests"}`

	for i := 1; i <= 31; i++ {
		resp := a.do(t, "POST", "/api/v1/auth/demo-login", map[string]any{}, forwardedFor("198.51.100.22"))
		if i <= 30 && resp.status != 200 {
			t.Fatalf("demo-login #%d = %d %s, want 200", i, resp.status, resp.body)
		}
		if i == 31 {
			wantResponse(t, resp, 429, throttled)
		}
	}

	for i := 1; i <= 6; i++ {
		resp := a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": "e2e_test_limit@sentinel.com", "password": "WrongPassword123"},
			forwardedFor("198.51.100.23"))
		if i <= 5 {
			wantResponse(t, resp, 401, incorrectCredentials)
		} else {
			wantResponse(t, resp, 429, throttled)
			if resp.header.Get("Retry-After") == "" {
				t.Fatal("429 without Retry-After")
			}
		}
	}

	for i := 1; i <= 6; i++ {
		resp := a.do(t, "POST", "/api/v1/users",
			map[string]any{"name": "Invalid", "email": "invalid", "username": "invalid", "password": "bad"},
			forwardedFor("198.51.100.24"))
		want := 400
		if i == 6 {
			want = 429
		}
		if resp.status != want {
			t.Fatalf("register #%d = %d %s, want %d", i, resp.status, resp.body, want)
		}
	}
	if countUsers(t, a) != 1 {
		t.Fatal("throttled or invalid registrations created users")
	}
}

func TestE2EAuthStatusOwnerCannotLogInAndDemoLoginSkipsIt(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	demoEmail, _ := demoCredentials(t)
	seedDemoAccount(t, a)
	ownerEmail := "status-test-owner@example.test"
	status := seed.Seeder{DB: a.pool, Log: func(string) {}, Getenv: func(key string) string {
		if key == "STATUS_OWNER_EMAIL" {
			return ownerEmail
		}
		return os.Getenv(key)
	}}
	manifest := []any{map[string]any{"seed_key": "owner-login", "name": "Owner login", "target": "https://example.com"}}
	if err := status.Status(context.Background(), manifest); err != nil {
		t.Fatalf("status seed: %v", err)
	}

	wantResponse(t, a.do(t, "POST", "/api/v1/auth/login",
		map[string]any{"username": ownerEmail, "password": seed.DisabledOwnerPassword}), 401, incorrectCredentials)

	payload := jwtPayload(t, tokenFrom(t, a.do(t, "POST", "/api/v1/auth/demo-login", map[string]any{})))
	if payload["sub"] != demoEmail || payload["sub"] == ownerEmail || payload["is_demo"] != true {
		t.Fatalf("demo-login payload = %v, want the demo account", payload)
	}
}
