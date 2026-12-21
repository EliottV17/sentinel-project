package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5"
)

func TestParseIntParam(t *testing.T) {
	for raw, want := range map[string]int64{"1": 1, "007": 7, "-5": -5, "2147483647": 2147483647} {
		if got, err := parseIntParam(raw); err != nil || got != want {
			t.Fatalf("parseIntParam(%q) = %d, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "abc", "1.5", "1e3", " 1", "+1", "0x10", "99999999999999999999"} {
		if _, err := parseIntParam(raw); err == nil {
			t.Fatalf("parseIntParam(%q) succeeded", raw)
		}
	}
}

func TestPathIDAndQueryIntWrite400(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /m/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		limit, ok := queryInt(w, r, "limit", 50)
		if !ok {
			return
		}
		writeJSON(w, 200, map[string]int64{"id": id, "limit": limit})
	})
	if rec := send(mux, "GET", "/m/12", "", nil); rec.Body.String() != `{"id":12,"limit":50}` {
		t.Fatalf("default limit: %s", rec.Body.String())
	}
	if rec := send(mux, "GET", "/m/12?limit=5", "", nil); rec.Body.String() != `{"id":12,"limit":5}` {
		t.Fatalf("limit: %s", rec.Body.String())
	}
	for _, target := range []string{"/m/abc", "/m/12?limit=x", "/m/12?limit=", "/m/12?limit=1&limit=2"} {
		assertError(t, send(mux, "GET", target, "", nil), 400, "Validation failed (numeric string is expected)", "Bad Request")
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		remote string
		xff    []string
		want   string
	}{
		{"198.51.100.7:4000", nil, "198.51.100.7"},
		{"10.0.0.2:4000", []string{"1.1.1.1, 198.51.100.99"}, "198.51.100.99"},
		{"10.0.0.2:4000", []string{"2.2.2.2", "203.0.113.5"}, "203.0.113.5"},
		{"10.0.0.2:4000", []string{"203.0.113.5 , "}, "203.0.113.5"},
		{"[2001:db8::1]:4000", nil, "2001:db8::1"},
		{"10.0.0.2:4000", []string{""}, "10.0.0.2"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = tc.remote
		for _, v := range tc.xff {
			req.Header.Add("X-Forwarded-For", v)
		}
		if got := clientIP(req); got != tc.want {
			t.Fatalf("clientIP(%+v) = %q, want %q", tc, got, tc.want)
		}
	}
}

func TestCORS(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })

	any := corsMiddleware([]string{"*"}, ok)
	rec := send(any, "GET", "/", "", map[string]string{"Origin": "http://evil.example"})
	if rec.Header().Get("Access-Control-Allow-Origin") != "http://evil.example" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" || !strings.Contains(rec.Header().Get("Vary"), "Origin") {
		t.Fatalf("wildcard headers = %v", rec.Header())
	}
	if rec := send(any, "GET", "/", "", nil); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("no Origin should not set ACAO: %v", rec.Header())
	}

	list := corsMiddleware([]string{"http://localhost:5173"}, ok)
	if rec := send(list, "GET", "/", "", map[string]string{"Origin": "http://localhost:5173"}); rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("allowed origin headers = %v", rec.Header())
	}
	rec = send(list, "GET", "/", "", map[string]string{"Origin": "http://other.example"})
	if rec.Code != 200 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("disallowed origin: %d %v", rec.Code, rec.Header())
	}

	called := false
	preflight := corsMiddleware([]string{"*"}, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	rec = send(preflight, "OPTIONS", "/api/v1/monitors/3", "", map[string]string{
		"Origin": "http://localhost:5173", "Access-Control-Request-Method": "PATCH",
		"Access-Control-Request-Headers": "authorization,content-type",
	})
	if called || rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" ||
		rec.Header().Get("Access-Control-Allow-Methods") != "GET,HEAD,PUT,PATCH,POST,DELETE" ||
		rec.Header().Get("Access-Control-Allow-Headers") != "authorization,content-type" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("preflight: called=%v %d %v", called, rec.Code, rec.Header())
	}
}

func TestRateLimiterFixedWindow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newRateLimiter(func() time.Time { return now })
	for i := 1; i <= 5; i++ {
		if ok, _ := limiter.hit("k", 5, time.Minute); !ok {
			t.Fatalf("hit %d blocked", i)
		}
	}
	now = now.Add(20*time.Second + 300*time.Millisecond)
	ok, retry := limiter.hit("k", 5, time.Minute)
	if ok || retry != 40 {
		t.Fatalf("6th hit: ok=%v retry=%d, want blocked with 40s", ok, retry)
	}
	if ok, _ := limiter.hit("other", 5, time.Minute); !ok {
		t.Fatal("independent key blocked")
	}
	now = now.Add(40 * time.Second)
	if ok, _ := limiter.hit("k", 5, time.Minute); !ok {
		t.Fatal("hit after window reset blocked")
	}
}

func TestRateLimiterSweepsExpiredWindows(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newRateLimiter(func() time.Time { return now })
	for _, key := range []string{"a", "b", "c"} {
		limiter.hit(key, 1, time.Second)
	}
	now = now.Add(rateLimitSweepInterval + time.Second)
	limiter.hit("d", 1, time.Hour)
	if n := limiter.size(); n != 1 {
		t.Fatalf("windows after sweep = %d, want 1", n)
	}
}

func TestRateLimiterDefaultWindowCap(t *testing.T) {
	if got := newRateLimiter(time.Now).maxWindows; got != 100_000 {
		t.Fatalf("maxWindows = %d, want 100000", got)
	}
}

func TestRateLimiterCapEvictsOldestLiveWindows(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newRateLimiter(func() time.Time { return now })
	limiter.maxWindows = 3
	for _, key := range []string{"a", "b", "c"} {
		limiter.hit(key, 1, time.Hour)
		now = now.Add(time.Second)
	}
	if ok, _ := limiter.hit("d", 1, time.Hour); !ok {
		t.Fatal("new key blocked at the cap")
	}
	if n := limiter.size(); n != 3 {
		t.Fatalf("windows = %d, want 3", n)
	}
	// b, c and d are still live; a (the oldest) was evicted, so it starts a new window.
	for _, key := range []string{"b", "c", "d"} {
		if ok, _ := limiter.hit(key, 1, time.Hour); ok {
			t.Fatalf("%s lost its window", key)
		}
	}
	if ok, _ := limiter.hit("a", 1, time.Hour); !ok {
		t.Fatal("oldest window a was not evicted")
	}
	if n := limiter.size(); n != 3 {
		t.Fatalf("windows = %d, want 3", n)
	}
}

func TestRateLimiterCapSweepsExpiredBeforeEvicting(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newRateLimiter(func() time.Time { return now })
	limiter.maxWindows = 3
	limiter.hit("short", 1, time.Second)
	now = now.Add(time.Second)
	limiter.hit("b", 1, time.Hour)
	limiter.hit("c", 1, time.Hour)
	now = now.Add(time.Second) // "short" expired, well before the periodic sweep
	if ok, _ := limiter.hit("d", 1, time.Hour); !ok {
		t.Fatal("new key blocked at the cap")
	}
	for _, key := range []string{"b", "c", "d"} {
		if ok, _ := limiter.hit(key, 1, time.Hour); ok {
			t.Fatalf("live window %s was evicted although an expired one was available", key)
		}
	}
}

func TestRateLimiterNeverExceedsCap(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newRateLimiter(func() time.Time { return now })
	limiter.maxWindows = 50
	for i := 0; i < 1000; i++ {
		limiter.hit("ip-"+strconv.Itoa(i), 5, time.Hour)
		now = now.Add(time.Millisecond)
		if n := limiter.size(); n > 50 {
			t.Fatalf("after %d keys: windows = %d, want <= 50", i+1, n)
		}
	}
}

func TestRateLimiterConcurrent(t *testing.T) {
	limiter := newRateLimiter(time.Now)
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := limiter.hit("k", 50, time.Minute); ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != 50 {
		t.Fatalf("allowed = %d, want 50", allowed)
	}
}

func TestThrottleMiddleware429(t *testing.T) {
	s := unitServer(t, nil)
	now := time.Unix(1_800_000_000, 0)
	s.limiter = newRateLimiter(func() time.Time { return now })
	h := s.throttle("POST /x", []throttleRule{{"auth", 2, time.Minute}}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401) // failed requests still count
	}))
	headers := map[string]string{"X-Forwarded-For": "203.0.113.9"}
	for i := 0; i < 2; i++ {
		if rec := send(h, "POST", "/x", "", headers); rec.Code != 401 {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
	rec := send(h, "POST", "/x", "", headers)
	if rec.Code != 429 || rec.Body.String() != `{"statusCode":429,"message":"ThrottlerException: Too Many Requests"}` ||
		rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("429: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if rec := send(h, "POST", "/x", "", map[string]string{"X-Forwarded-For": "203.0.113.10"}); rec.Code != 401 {
		t.Fatalf("other IP: %d", rec.Code)
	}
}

func TestAuthenticate(t *testing.T) {
	s := unitServer(t, nil)
	now := time.Now()
	users := map[string]store.User{
		"active@example.com":   {ID: 1, Email: "active@example.com", IsActive: true},
		"inactive@example.com": {ID: 2, Email: "inactive@example.com", IsActive: false},
	}
	s.lookupUser = func(_ context.Context, email string) (store.User, error) {
		if email == "broken@example.com" {
			return store.User{}, errors.New("db down")
		}
		if u, ok := users[email]; ok {
			return u, nil
		}
		return store.User{}, pgx.ErrNoRows
	}
	h := s.authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"id": currentUser(r).ID})
	}))
	token := func(sub string, ttl time.Duration) string {
		tok, err := auth.Sign("unit-secret", sub, false, ttl, now)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	bearer := func(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

	if rec := send(h, "GET", "/", "", bearer(token("active@example.com", time.Hour))); rec.Body.String() != `{"id":1}` {
		t.Fatalf("valid token: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(h, "GET", "/", "", map[string]string{"Authorization": "bearer " + token("active@example.com", time.Hour)}); rec.Code != 200 {
		t.Fatalf("lowercase scheme: %d", rec.Code)
	}
	wrongSecret, _ := auth.Sign("other", "active@example.com", false, time.Hour, now)
	for _, headers := range []map[string]string{
		nil, {"Authorization": "Basic abc"}, {"Authorization": "Bearer"}, bearer("garbage"),
		bearer(wrongSecret), bearer(token("active@example.com", -time.Minute)),
	} {
		assertError(t, send(h, "GET", "/", "", headers), 401, "Not authenticated", "Unauthorized")
	}
	assertError(t, send(h, "GET", "/", "", bearer(token("", time.Hour))), 401, "Could not validate credentials", "Unauthorized")
	assertError(t, send(h, "GET", "/", "", bearer(token("ghost@example.com", time.Hour))), 401, "Could not validate credentials", "Unauthorized")
	assertError(t, send(h, "GET", "/", "", bearer(token("inactive@example.com", time.Hour))), 400, "Inactive user", "Bad Request")
	assertError(t, send(h, "GET", "/", "", bearer(token("broken@example.com", time.Hour))), 500, "Internal server error", "")
}
