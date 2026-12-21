//go:build e2e

package api

import "testing"

func TestE2ERoot(t *testing.T) {
	a := newTestAPI(t, nil)
	resp := a.do(t, "GET", "/", nil)
	if resp.status != 200 || string(resp.body) != `{"message":"Sentinel API está en línea y vigilando"}` {
		t.Fatalf("GET / = %d %s", resp.status, resp.body)
	}
}

func TestE2EHealthReportsDatabaseReadiness(t *testing.T) {
	a := newTestAPI(t, nil)
	resp := a.do(t, "GET", "/api/v1/health", nil)
	if resp.status != 200 || string(resp.body) != `{"status":"ok"}` {
		t.Fatalf("health = %d %s", resp.status, resp.body)
	}
	if resp := a.do(t, "GET", "/api/v1/health/", nil); resp.status != 200 {
		t.Fatalf("health/ = %d", resp.status)
	}
}

func TestE2EHealthUnavailableWhenDatabaseFails(t *testing.T) {
	pool := openTestPool(t, "")
	a := newTestAPIWithPool(t, pool, nil)
	pool.Close()
	resp := a.do(t, "GET", "/api/v1/health", nil)
	if resp.status != 503 ||
		string(resp.body) != `{"statusCode":503,"message":"Database unavailable","error":"Service Unavailable"}` {
		t.Fatalf("health = %d %s", resp.status, resp.body)
	}
}

func TestE2EProtectedRouteRequiresToken(t *testing.T) {
	a := newTestAPI(t, nil)
	resp := a.do(t, "GET", "/api/v1/users/me", nil)
	if resp.status != 401 || string(resp.body) != `{"statusCode":401,"message":"Not authenticated","error":"Unauthorized"}` {
		t.Fatalf("users/me = %d %s", resp.status, resp.body)
	}
}

func TestE2EJWTMiddlewareUsesDatabaseUser(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	inactive := a.createUser(t, testUser{Email: "inactive-e2e@example.com", Inactive: true})
	resp := a.do(t, "GET", "/api/v1/monitors", nil, requestOptions{Token: a.token(t, inactive)})
	if resp.status != 400 || string(resp.body) != `{"statusCode":400,"message":"Inactive user","error":"Bad Request"}` {
		t.Fatalf("inactive = %d %s", resp.status, resp.body)
	}
	ghost := inactive
	ghost.Email = "ghost-e2e@example.com"
	resp = a.do(t, "GET", "/api/v1/monitors", nil, requestOptions{Token: a.token(t, ghost)})
	if resp.status != 401 || string(resp.body) != `{"statusCode":401,"message":"Could not validate credentials","error":"Unauthorized"}` {
		t.Fatalf("unknown user = %d %s", resp.status, resp.body)
	}
}

func TestE2EUnknownRouteIsNestNotFound(t *testing.T) {
	a := newTestAPI(t, nil)
	resp := a.do(t, "DELETE", "/api/v1/health?x=1", nil)
	if resp.status != 404 || string(resp.body) != `{"statusCode":404,"message":"Cannot DELETE /api/v1/health?x=1","error":"Not Found"}` {
		t.Fatalf("404 = %d %s", resp.status, resp.body)
	}
}
