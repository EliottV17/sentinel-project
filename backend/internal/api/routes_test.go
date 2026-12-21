package api

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
)

var wantRoutes = []string{
	"DELETE /api/v1/monitors/{id}",
	"GET /",
	"GET /api/v1/health",
	"GET /api/v1/monitors",
	"GET /api/v1/monitors/{id}/alerts",
	"GET /api/v1/monitors/{id}/history",
	"GET /api/v1/public/status",
	"GET /api/v1/users/me",
	"PATCH /api/v1/monitors/{id}",
	"POST /api/v1/auth/demo-login",
	"POST /api/v1/auth/login",
	"POST /api/v1/monitors",
	"POST /api/v1/users",
}

var wantPublic = []string{
	"GET /",
	"GET /api/v1/health",
	"GET /api/v1/public/status",
	"POST /api/v1/auth/demo-login",
	"POST /api/v1/auth/login",
	"POST /api/v1/users",
}

func TestRouteInventory(t *testing.T) {
	s := unitServer(t, nil)
	var all, public []string
	for _, rt := range s.routeTable() {
		id := rt.method + " " + rt.path
		all = append(all, id)
		if rt.public {
			public = append(public, id)
		}
		if rt.handler == nil {
			t.Fatalf("%s has no handler", id)
		}
	}
	sort.Strings(all)
	sort.Strings(public)
	if !reflect.DeepEqual(all, wantRoutes) {
		t.Fatalf("routes = %q\nwant     %q", all, wantRoutes)
	}
	if !reflect.DeepEqual(public, wantPublic) {
		t.Fatalf("public = %q\nwant     %q", public, wantPublic)
	}
}

func samplePath(path string) string { return strings.ReplaceAll(path, "{id}", "1") }

func TestEveryRouteAnswersWithAndWithoutTrailingSlash(t *testing.T) {
	s := unitServer(t, nil)
	h := s.Handler()
	for _, rt := range s.routeTable() {
		paths := []string{samplePath(rt.path)}
		if rt.path != "/" {
			paths = append(paths, samplePath(rt.path)+"/")
		}
		for _, path := range paths {
			rec := send(h, rt.method, path, "", nil)
			switch {
			case !rt.public:
				assertError(t, rec, 401, "Not authenticated", "Unauthorized")
			case rt.method == "POST":
				// Empty body: validation (400) or, without DEMO_USER_EMAIL, demo login unavailable (503).
				want := 400
				if strings.HasSuffix(rt.path, "/demo-login") {
					want = 503
				}
				if rec.Code != want {
					t.Fatalf("%s %s: %d %s, want %d", rt.method, path, rec.Code, rec.Body.String(), want)
				}
			default:
				if rec.Code != 200 {
					t.Fatalf("%s %s: %d %s", rt.method, path, rec.Code, rec.Body.String())
				}
			}
		}
	}
}

func TestUnknownRoutesAndMethodsAreNestNotFound(t *testing.T) {
	h := unitServer(t, nil).Handler()
	for _, tc := range []struct{ method, target string }{
		{"GET", "/nope"},
		{"GET", "/nope?x=1"},
		{"GET", "/api"},
		{"GET", "/api/v1"},
		{"DELETE", "/api/v1/health"},
		{"POST", "/"},
		{"PUT", "/api/v1/monitors/1"},
		{"PATCH", "/api/v1/monitors/"},
		{"GET", "/api/v1/users/me/extra"},
		{"GET", "/api/v1/monitors/1/history/extra"},
		{"GET", "/health"},
	} {
		rec := send(h, tc.method, tc.target, "", nil)
		assertError(t, rec, 404, "Cannot "+tc.method+" "+tc.target, "Not Found")
	}
}

func TestRootAndHealthBodies(t *testing.T) {
	s := unitServer(t, nil)
	h := s.Handler()
	if rec := send(h, "GET", "/", "", nil); rec.Body.String() != `{"message":"Sentinel API está en línea y vigilando"}` {
		t.Fatalf("root = %s", rec.Body.String())
	}
	if rec := send(h, "GET", "/api/v1/health", "", nil); rec.Body.String() != `{"status":"ok"}` {
		t.Fatalf("health = %s", rec.Body.String())
	}
	s.ping = func(context.Context) error { return errors.New("down") }
	assertError(t, send(h, "GET", "/api/v1/health", "", nil), 503, "Database unavailable", "Service Unavailable")
}

func TestMalformedJSONIsRejectedBeforeRouting(t *testing.T) {
	h := unitServer(t, nil).Handler()
	rec := send(h, "POST", "/api/v1/monitors", "{", map[string]string{"Content-Type": "application/json"})
	if rec.Code != 400 {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestCORSAppliesToEveryResponse(t *testing.T) {
	h := unitServer(t, nil).Handler()
	for _, target := range []string{"/", "/nope", "/api/v1/users/me"} {
		rec := send(h, "GET", target, "", map[string]string{"Origin": "http://localhost:5173"})
		if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
			t.Fatalf("%s: headers %v", target, rec.Header())
		}
	}
	rec := send(h, "OPTIONS", "/api/v1/users/", "", map[string]string{"Origin": "http://localhost:5173", "Access-Control-Request-Method": "POST"})
	if rec.Code != 204 {
		t.Fatalf("preflight status = %d", rec.Code)
	}
}

func TestRouteThrottlers(t *testing.T) {
	cases := []struct {
		method, path string
		limit        int
	}{
		{"POST", "/api/v1/auth/login", 5},
		{"POST", "/api/v1/users", 5},
		{"POST", "/api/v1/auth/demo-login", 30},
		{"POST", "/api/v1/monitors", 20},
		{"PATCH", "/api/v1/monitors/7", 20},
	}
	for _, tc := range cases {
		h := unitServer(t, nil).Handler()
		headers := map[string]string{"X-Forwarded-For": "203.0.113.50"}
		for i := 1; i <= tc.limit; i++ {
			path := tc.path
			if i%2 == 0 {
				path += "/" // the trailing-slash form shares the same window
			}
			if rec := send(h, tc.method, path, "", headers); rec.Code == 429 {
				t.Fatalf("%s %s: request %d throttled", tc.method, tc.path, i)
			}
		}
		rec := send(h, tc.method, tc.path, "", headers)
		if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
			t.Fatalf("%s %s: request %d = %d, want 429 with Retry-After", tc.method, tc.path, tc.limit+1, rec.Code)
		}
		if rec := send(h, tc.method, tc.path, "", map[string]string{"X-Forwarded-For": "203.0.113.51"}); rec.Code == 429 {
			t.Fatalf("%s %s: other client throttled", tc.method, tc.path)
		}
	}
}

func TestUnthrottledReadsUseOnlyDefaultLimit(t *testing.T) {
	h := unitServer(t, nil).Handler()
	for i := 0; i < 40; i++ {
		if rec := send(h, "GET", "/api/v1/monitors", "", nil); rec.Code != 401 {
			t.Fatalf("request %d = %d", i, rec.Code)
		}
	}
}

func TestDefaultThrottlerOnEveryRoute(t *testing.T) {
	h := unitServer(t, map[string]string{"THROTTLE_DEFAULT_LIMIT": "3"}).Handler()
	for i := 0; i < 3; i++ {
		if rec := send(h, "GET", "/", "", nil); rec.Code != 200 {
			t.Fatalf("request %d = %d", i, rec.Code)
		}
	}
	rec := send(h, "GET", "/", "", nil)
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("4th = %d %v", rec.Code, rec.Header())
	}
	// Separate route, separate window.
	if rec := send(h, "GET", "/api/v1/health", "", nil); rec.Code != 200 {
		t.Fatalf("health = %d", rec.Code)
	}
	// Unknown routes are never throttled.
	for i := 0; i < 5; i++ {
		if rec := send(h, "GET", "/nope", "", nil); rec.Code != 404 {
			t.Fatalf("unknown = %d", rec.Code)
		}
	}
}
