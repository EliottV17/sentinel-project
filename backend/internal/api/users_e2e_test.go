//go:build e2e

// Port of sentinel-api/test/auth-users.e2e-spec.ts (users part).
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
)

var isoMillis = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

func registration(email, username string) map[string]any {
	return map[string]any{
		"name": "John", "last_name": "Doe", "username": username, "email": email, "password": "Password123",
	}
}

func TestE2EUsersRegister(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	email, username := "e2e_test_register@sentinel.com", "user1700000001"
	body := registration(email, username)
	body["phonenumber"] = "123456789"

	resp := a.do(t, "POST", "/api/v1/users", body)
	if resp.status != 201 {
		t.Fatalf("register = %d %s, want 201", resp.status, resp.body)
	}
	user := resp.object(t)
	keys := make([]string, 0, len(user))
	for k := range user {
		keys = append(keys, k)
	}
	wantKeys := "created_at,email,id,is_active,is_demo,last_name,name,phonenumber,status,updated_at,username"
	if got := strings.Join(sortedStrings(keys), ","); got != wantKeys {
		t.Fatalf("user keys = %s, want %s", got, wantKeys)
	}
	if user["email"] != email || user["username"] != username || user["name"] != "John" || user["last_name"] != "Doe" ||
		user["phonenumber"] != "123456789" || user["status"] != "Active" || user["is_active"] != true ||
		user["is_demo"] != false {
		t.Fatalf("user = %s", resp.body)
	}
	if _, ok := user["id"].(float64); !ok {
		t.Fatalf("id = %v, want a number", user["id"])
	}
	for _, key := range []string{"created_at", "updated_at"} {
		if s, _ := user[key].(string); !isoMillis.MatchString(s) {
			t.Fatalf("%s = %v, want ISO-8601 with milliseconds", key, user[key])
		}
	}

	stored, err := a.queries.GetUserByEmail(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored.Password, "$argon2id$v=19$m=65536,t=3,p=4$") || !auth.VerifyPassword(stored.Password, "Password123") {
		t.Fatalf("stored password %q is not the argon2id hash of the password", stored.Password)
	}

	// Without phonenumber (and with a trailing slash): phonenumber is null.
	resp = a.do(t, "POST", "/api/v1/users/", registration("e2e_test_nophone@sentinel.com", "nophone1"))
	if resp.status != 201 || resp.object(t)["phonenumber"] != nil {
		t.Fatalf("register without phone = %d %s", resp.status, resp.body)
	}

	// Form-encoded registration.
	resp = a.do(t, "POST", "/api/v1/users", url.Values{
		"name": {"Form"}, "last_name": {"User"}, "username": {"formuser1"},
		"email": {"e2e_test_form@sentinel.com"}, "password": {"Password123"},
	})
	if resp.status != 201 || resp.object(t)["username"] != "formuser1" {
		t.Fatalf("form register = %d %s", resp.status, resp.body)
	}
}

func TestE2EUsersRegisterValidationAndDuplicates(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	resp := a.do(t, "POST", "/api/v1/users", map[string]any{
		"name": "Invalid", "last_name": "User", "username": "invaliduser1",
		"email": "invalid@sentinel.com", "password": "onlyletters",
	})
	wantResponse(t, resp, 400,
		`{"statusCode":400,"message":["Password must contain both letters and numbers"],"error":"Bad Request"}`)

	email := "e2e_test_dup@sentinel.com"
	if resp := a.do(t, "POST", "/api/v1/users", registration(email, "dupuser1")); resp.status != 201 {
		t.Fatalf("register = %d %s", resp.status, resp.body)
	}
	emailTaken := `{"statusCode":400,"message":"Email already registered","error":"Bad Request"}`
	usernameTaken := `{"statusCode":400,"message":"Username already taken","error":"Bad Request"}`
	wantResponse(t, a.do(t, "POST", "/api/v1/users", registration(email, "anotherusername")), 400, emailTaken)
	wantResponse(t, a.do(t, "POST", "/api/v1/users", registration("e2e_test_other@sentinel.com", "dupuser1")), 400, usernameTaken)
	// Both taken: the email is checked first.
	wantResponse(t, a.do(t, "POST", "/api/v1/users", registration(email, "dupuser1")), 400, emailTaken)
	if n := countUsers(t, a); n != 1 {
		t.Fatalf("users = %d, want 1", n)
	}
}

type raceResult struct {
	status int
	body   string
	err    error
}

// concurrentRegistrations posts the bodies at once, each from its own client IP.
func concurrentRegistrations(t *testing.T, a *testAPI, bodies []map[string]any) []raceResult {
	t.Helper()
	results := make(chan raceResult, len(bodies))
	var start sync.WaitGroup
	start.Add(1)
	for i, body := range bodies {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			start.Wait()
			req, err := http.NewRequest("POST", a.http.URL+"/api/v1/users", bytes.NewReader(payload))
			if err != nil {
				results <- raceResult{err: err}
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
			resp, err := a.http.Client().Do(req)
			if err != nil {
				results <- raceResult{err: err}
				return
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			results <- raceResult{status: resp.StatusCode, body: string(data), err: err}
		}()
	}
	start.Done()
	out := make([]raceResult, 0, len(bodies))
	for range bodies {
		result := <-results
		if result.err != nil {
			t.Fatalf("concurrent register: %v", result.err)
		}
		out = append(out, result)
	}
	return out
}

func TestE2EUsersConcurrentDuplicatesAreBadRequests(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	const n = 6
	cases := []struct {
		name    string
		body    func(i int) map[string]any
		message string
	}{
		{"same email and username", func(int) map[string]any {
			return registration("e2e_test_race@sentinel.com", "raceuser1")
		}, `{"statusCode":400,"message":"Email already registered","error":"Bad Request"}`},
		{"same username", func(i int) map[string]any {
			return registration(fmt.Sprintf("e2e_test_race%d@sentinel.com", i), "raceuser2")
		}, `{"statusCode":400,"message":"Username already taken","error":"Bad Request"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bodies := make([]map[string]any, n)
			for i := range bodies {
				bodies[i] = tc.body(i)
			}
			created := 0
			for _, resp := range concurrentRegistrations(t, a, bodies) {
				switch {
				case resp.status == 201:
					created++
				case resp.status == 400 && resp.body == tc.message:
				default:
					t.Fatalf("concurrent register = %d %s, want 201 or %s", resp.status, resp.body, tc.message)
				}
			}
			if created != 1 {
				t.Fatalf("created = %d, want exactly 1", created)
			}
		})
	}
}

func TestE2EUsersMe(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	wantResponse(t, a.do(t, "GET", "/api/v1/users/me", nil), 401,
		`{"statusCode":401,"message":"Not authenticated","error":"Unauthorized"}`)

	email, username := "e2e_test_me@sentinel.com", "meuser1"
	if resp := a.do(t, "POST", "/api/v1/users", registration(email, username)); resp.status != 201 {
		t.Fatalf("register = %d %s", resp.status, resp.body)
	}
	token := tokenFrom(t, a.do(t, "POST", "/api/v1/auth/login", map[string]any{"username": email, "password": "Password123"}))
	resp := a.do(t, "GET", "/api/v1/users/me", nil, requestOptions{Token: token})
	me := resp.object(t)
	if resp.status != 200 || me["email"] != email || me["username"] != username || me["is_demo"] != false {
		t.Fatalf("users/me = %d %s", resp.status, resp.body)
	}
	if _, leaked := me["password"]; leaked {
		t.Fatal("users/me leaks the password")
	}
}

func sortedStrings(values []string) []string {
	out := append([]string(nil), values...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
