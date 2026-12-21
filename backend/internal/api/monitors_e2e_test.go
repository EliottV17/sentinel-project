//go:build e2e

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Ports sentinel-api/test/monitors.e2e-spec.ts plus the monitor contract rules.

func (a *testAPI) monitorCount(t *testing.T, userID int32) int64 {
	t.Helper()
	n, err := a.queries.CountMonitorsByUser(context.Background(), userID)
	if err != nil {
		t.Fatalf("count monitors: %v", err)
	}
	return n
}

func (a *testAPI) isPublic(t *testing.T, monitorID int32) bool {
	t.Helper()
	m, err := a.queries.GetMonitor(context.Background(), monitorID)
	if err != nil {
		t.Fatalf("get monitor %d: %v", monitorID, err)
	}
	return m.IsPublic
}

func (a *testAPI) insertAlert(t *testing.T, monitorID int32, alertType, message string, createdAt time.Time) int32 {
	t.Helper()
	var id int32
	err := a.pool.QueryRow(context.Background(),
		`INSERT INTO alert (monitor_id, alert_type, message, created_at) VALUES ($1, $2, $3, $4) RETURNING id`,
		monitorID, alertType, message, createdAt.UTC()).Scan(&id)
	if err != nil {
		t.Fatalf("insert alert: %v", err)
	}
	return id
}

func expectStatus(t *testing.T, resp testResponse, status int) {
	t.Helper()
	if resp.status != status {
		t.Fatalf("status = %d, want %d (body %s)", resp.status, status, resp.body)
	}
}

func expectBody(t *testing.T, resp testResponse, status int, body string) {
	t.Helper()
	if resp.status != status || string(resp.body) != body {
		t.Fatalf("got %d %s\nwant %d %s", resp.status, resp.body, status, body)
	}
}

func monitorID(t *testing.T, resp testResponse) int32 {
	t.Helper()
	id, ok := resp.object(t)["id"].(float64)
	if !ok {
		t.Fatalf("no id in %s", resp.body)
	}
	return int32(id)
}

func TestE2EMonitorDemoFrequencyQuotaAndPublicFlag(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	demo := a.createUser(t, testUser{Email: "demo-quota@sentinel.test", Demo: true})
	opts := requestOptions{Token: a.token(t, demo)}
	minFrequency := a.cfg.DemoMinFrequency

	low := a.do(t, "POST", "/api/v1/monitors", map[string]any{
		"name": "E2E demo quota low frequency", "target": "https://example.com", "frequency": max(10, minFrequency-1),
	}, opts)
	expectBody(t, low, 400, fmt.Sprintf(`{"statusCode":400,"message":"Monitor frequency cannot be less than %d seconds","error":"Bad Request"}`, minFrequency))

	var ids []int32
	for i := 0; i < a.cfg.DemoMaxMonitors; i++ {
		created := a.do(t, "POST", "/api/v1/monitors", map[string]any{
			"name": fmt.Sprintf("E2E demo quota %d", i), "target": "https://example.com", "frequency": minFrequency,
		}, opts)
		expectStatus(t, created, 201)
		ids = append(ids, monitorID(t, created))
	}
	fourth := a.do(t, "POST", "/api/v1/monitors", map[string]any{
		"name": "E2E demo quota fourth", "target": "https://example.com", "frequency": minFrequency,
	}, opts)
	expectBody(t, fourth, 400, fmt.Sprintf(`{"statusCode":400,"message":"Monitor limit reached. Maximum allowed: %d monitors","error":"Bad Request"}`, a.cfg.DemoMaxMonitors))

	lowPatch := a.do(t, "PATCH", fmt.Sprintf("/api/v1/monitors/%d", ids[0]), map[string]any{"frequency": max(10, minFrequency-1)}, opts)
	expectBody(t, lowPatch, 400, fmt.Sprintf(`{"statusCode":400,"message":"Monitor frequency cannot be less than %d seconds","error":"Bad Request"}`, minFrequency))

	publicAttempt := a.do(t, "POST", "/api/v1/monitors", map[string]any{
		"name": "E2E demo quota public", "target": "https://example.com", "frequency": minFrequency, "is_public": true,
	}, opts)
	expectBody(t, publicAttempt, 400, `{"statusCode":400,"message":["property is_public should not exist"],"error":"Bad Request"}`)

	demoPatch := a.do(t, "PATCH", fmt.Sprintf("/api/v1/monitors/%d", ids[0]), map[string]any{"is_public": true}, opts)
	expectBody(t, demoPatch, 400, `{"statusCode":400,"message":["property is_public should not exist"],"error":"Bad Request"}`)
	if a.isPublic(t, ids[0]) {
		t.Fatal("demo PATCH stored is_public")
	}
	if n := a.monitorCount(t, demo.ID); n != int64(a.cfg.DemoMaxMonitors) {
		t.Fatalf("demo monitors = %d, want %d", n, a.cfg.DemoMaxMonitors)
	}
}

func TestE2EMonitorCreateRequiresAuth(t *testing.T) {
	a := newTestAPI(t, nil)
	resp := a.do(t, "POST", "/api/v1/monitors", map[string]any{"name": "No Auth Monitor", "target": "https://example.com"})
	expectBody(t, resp, 401, `{"statusCode":401,"message":"Not authenticated","error":"Unauthorized"}`)
}

func TestE2EMonitorCreateRejections(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	owner := a.createUser(t, testUser{Email: "owner-reject@sentinel.test"})
	opts := requestOptions{Token: a.token(t, owner)}

	lowFrequency := a.do(t, "POST", "/api/v1/monitors", map[string]any{
		"name": "Low Frequency Monitor", "target": "https://example.com", "frequency": 5,
	}, opts)
	expectStatus(t, lowFrequency, 400)
	if !strings.Contains(string(lowFrequency.body), "frequency") {
		t.Fatalf("frequency 5 body %s lacks frequency", lowFrequency.body)
	}

	tcp := a.do(t, "POST", "/api/v1/monitors", map[string]any{
		"name": "TCP Monitor", "target": "https://example.com", "check_type": "tcp",
	}, opts)
	expectBody(t, tcp, 400, `{"statusCode":400,"message":"Unknown checker type: tcp","error":"Bad Request"}`)

	for _, target := range []string{
		"http://localhost:8000",
		"http://127.0.0.1:8000",
		"http://169.254.169.254/latest/meta-data",
		"http://10.0.0.1/status",
		"http://192.168.1.1",
		"http://db:5432",
	} {
		resp := a.do(t, "POST", "/api/v1/monitors", map[string]any{"name": "Malicious Monitor", "target": target, "frequency": 60}, opts)
		expectStatus(t, resp, 400)
		if !strings.Contains(string(resp.body), "target") {
			t.Fatalf("target %s: body %s lacks target", target, resp.body)
		}
	}

	publicAttempt := a.do(t, "POST", "/api/v1/monitors", map[string]any{
		"name": "Public attempt", "target": "https://example.com", "frequency": 60, "is_public": true,
	}, opts)
	expectBody(t, publicAttempt, 400, `{"statusCode":400,"message":["property is_public should not exist"],"error":"Bad Request"}`)
	if n := a.monitorCount(t, owner.ID); n != 0 {
		t.Fatalf("rejected creates stored %d monitors", n)
	}
}

func TestE2EMonitorLifecycle(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	owner := a.createUser(t, testUser{Email: "monowner@sentinel.test"})
	other := a.createUser(t, testUser{Email: "monother@sentinel.test"})
	ownerOpts := requestOptions{Token: a.token(t, owner)}
	otherOpts := requestOptions{Token: a.token(t, other)}

	before := time.Now().UTC().Add(-time.Second)
	created := a.do(t, "POST", "/api/v1/monitors/", map[string]any{
		"name": "Production API", "target": "https://example.com", "check_type": "http", "frequency": 60,
	}, ownerOpts)
	expectStatus(t, created, 201)
	body := created.object(t)
	id := monitorID(t, created)
	createdAt, err := time.Parse("2006-01-02T15:04:05.000Z", fmt.Sprint(body["created_at"]))
	if err != nil || createdAt.Before(before) || createdAt.After(time.Now().UTC().Add(time.Second)) {
		t.Fatalf("created_at %v (%v) is not a UTC ms timestamp of now", body["created_at"], err)
	}
	want := fmt.Sprintf(`{"id":%d,"name":"Production API","target":"https://example.com","check_type":"http","check_config":{},`+
		`"frequency":60,"state":"Active","last_state":null,"last_checked_at":null,"consecutive_failures":0,"created_at":%q,"user_id":%d}`,
		id, body["created_at"], owner.ID)
	if string(created.body) != want {
		t.Fatalf("create body\n got %s\nwant %s", created.body, want)
	}

	publicPatch := a.do(t, "PATCH", fmt.Sprintf("/api/v1/monitors/%d", id), map[string]any{"is_public": true}, ownerOpts)
	expectStatus(t, publicPatch, 400)
	if a.isPublic(t, id) {
		t.Fatal("PATCH stored is_public")
	}

	// Fill the quota directly (MAX_MONITORS_PER_USER), then the next create is rejected.
	for i := 2; i <= a.cfg.MaxMonitorsPerUser; i++ {
		a.insertMonitor(t, testMonitor{UserID: owner.ID, Name: fmt.Sprintf("Quota Monitor %d", i), Target: fmt.Sprintf("https://example%d.com", i)})
	}
	excess := a.do(t, "POST", "/api/v1/monitors", map[string]any{
		"name": "Excess Monitor 11", "target": "https://example11.com", "frequency": 60,
	}, ownerOpts)
	expectBody(t, excess, 400, fmt.Sprintf(`{"statusCode":400,"message":"Monitor limit reached. Maximum allowed: %d monitors","error":"Bad Request"}`, a.cfg.MaxMonitorsPerUser))

	otherID := a.insertMonitor(t, testMonitor{UserID: other.ID, Name: "Other monitor"})

	list := a.do(t, "GET", "/api/v1/monitors", nil, ownerOpts)
	expectStatus(t, list, 200)
	items := list.array(t)
	if len(items) != a.cfg.MaxMonitorsPerUser {
		t.Fatalf("list has %d monitors, want %d", len(items), a.cfg.MaxMonitorsPerUser)
	}
	lastID := 0.0
	for i, item := range items {
		m := item.(map[string]any)
		if m["user_id"] != float64(owner.ID) || m["id"].(float64) <= lastID {
			t.Fatalf("item %d = %v: not own or not ordered by id", i, m)
		}
		lastID = m["id"].(float64)
	}
	if items[0].(map[string]any)["name"] != "Production API" {
		t.Fatalf("first monitor = %v", items[0])
	}
	if empty := a.do(t, "GET", "/api/v1/monitors/", nil, requestOptions{Token: a.token(t, a.createUser(t, testUser{Email: "nomonitors@sentinel.test"}))}); string(empty.body) != "[]" {
		t.Fatalf("empty list = %d %s", empty.status, empty.body)
	}

	updated := a.do(t, "PATCH", fmt.Sprintf("/api/v1/monitors/%d", id), map[string]any{"name": "Updated Production API", "frequency": 120}, ownerOpts)
	expectStatus(t, updated, 200)
	u := updated.object(t)
	if u["name"] != "Updated Production API" || u["frequency"] != float64(120) || u["target"] != "https://example.com" ||
		u["created_at"] != body["created_at"] {
		t.Fatalf("updated = %s", updated.body)
	}

	// Only sent fields change; null is treated as absent.
	nulls := a.do(t, "PATCH", fmt.Sprintf("/api/v1/monitors/%d/", id), map[string]any{"name": nil, "frequency": nil, "check_config": map[string]any{"timeout": 5}}, ownerOpts)
	expectStatus(t, nulls, 200)
	n := nulls.object(t)
	if n["name"] != "Updated Production API" || n["frequency"] != float64(120) || fmt.Sprint(n["check_config"]) != "map[timeout:5]" {
		t.Fatalf("null patch = %s", nulls.body)
	}

	notOwn := a.do(t, "PATCH", fmt.Sprintf("/api/v1/monitors/%d", otherID), map[string]any{"name": "steal"}, ownerOpts)
	expectBody(t, notOwn, 404, `{"statusCode":404,"message":"Monitor not found or you do not have permission to modify it.","error":"Not Found"}`)
	badType := a.do(t, "PATCH", fmt.Sprintf("/api/v1/monitors/%d", id), map[string]any{"check_type": "tcp"}, ownerOpts)
	expectBody(t, badType, 400, `{"statusCode":400,"message":"Unknown checker type: tcp","error":"Bad Request"}`)
	badTarget := a.do(t, "PATCH", fmt.Sprintf("/api/v1/monitors/%d", id), map[string]any{"target": "http://192.168.1.1"}, ownerOpts)
	expectStatus(t, badTarget, 400)
	if !strings.Contains(string(badTarget.body), "target") {
		t.Fatalf("bad target patch body %s", badTarget.body)
	}

	// History and alerts: newest first, limit honoured.
	now := time.Now().UTC().Truncate(time.Millisecond)
	oldCheck := a.insertCheck(t, id, "unhealthy", now.Add(-time.Minute))
	newCheck := a.insertCheck(t, id, "healthy", now)
	if _, err := a.pool.Exec(context.Background(),
		`UPDATE check_result SET status_code = 200, latency_ms = 150.0 WHERE id = $1`, newCheck); err != nil {
		t.Fatal(err)
	}
	history := a.do(t, "GET", fmt.Sprintf("/api/v1/monitors/%d/history?limit=10", id), nil, ownerOpts)
	wantHistory := fmt.Sprintf(`[{"id":%d,"monitor_id":%d,"state":"healthy","status_code":200,"latency_ms":150,"error_message":null,"created_at":%q},`+
		`{"id":%d,"monitor_id":%d,"state":"unhealthy","status_code":null,"latency_ms":null,"error_message":null,"created_at":%q}]`,
		newCheck, id, now.Format("2006-01-02T15:04:05.000Z"), oldCheck, id, now.Add(-time.Minute).Format("2006-01-02T15:04:05.000Z"))
	expectBody(t, history, 200, wantHistory)
	limited := a.do(t, "GET", fmt.Sprintf("/api/v1/monitors/%d/history?limit=1", id), nil, ownerOpts)
	if items := limited.array(t); len(items) != 1 || items[0].(map[string]any)["state"] != "healthy" {
		t.Fatalf("limit=1 history = %s", limited.body)
	}

	oldAlert := a.insertAlert(t, id, "down", "Endpoint unreachable", now.Add(-time.Minute))
	newAlert := a.insertAlert(t, id, "recovery", "Endpoint recovered", now)
	alerts := a.do(t, "GET", fmt.Sprintf("/api/v1/monitors/%d/alerts", id), nil, ownerOpts)
	wantAlerts := fmt.Sprintf(`[{"id":%d,"monitor_id":%d,"alert_type":"recovery","message":"Endpoint recovered","created_at":%q},`+
		`{"id":%d,"monitor_id":%d,"alert_type":"down","message":"Endpoint unreachable","created_at":%q}]`,
		newAlert, id, now.Format("2006-01-02T15:04:05.000Z"), oldAlert, id, now.Add(-time.Minute).Format("2006-01-02T15:04:05.000Z"))
	expectBody(t, alerts, 200, wantAlerts)
	noAlerts := a.do(t, "GET", fmt.Sprintf("/api/v1/monitors/%d/alerts?limit=0", id), nil, ownerOpts)
	expectBody(t, noAlerts, 200, `[]`)

	const forbidden = `{"statusCode":403,"message":"No tienes permiso para ver el historial de este monitor","error":"Forbidden"}`
	const missing = `{"statusCode":404,"message":"Monitor no encontrado","error":"Not Found"}`
	expectBody(t, a.do(t, "GET", fmt.Sprintf("/api/v1/monitors/%d/history", id), nil, otherOpts), 403, forbidden)
	expectBody(t, a.do(t, "GET", fmt.Sprintf("/api/v1/monitors/%d/alerts", id), nil, otherOpts), 403, forbidden)
	expectBody(t, a.do(t, "GET", "/api/v1/monitors/999999/history", nil, ownerOpts), 404, missing)
	expectBody(t, a.do(t, "GET", "/api/v1/monitors/999999/alerts", nil, ownerOpts), 404, missing)

	const cannotDelete = `{"statusCode":404,"message":"Monitor not found or you don't have permission to delete it","error":"Not Found"}`
	expectBody(t, a.do(t, "DELETE", fmt.Sprintf("/api/v1/monitors/%d", id), nil, otherOpts), 404, cannotDelete)
	deleted := a.do(t, "DELETE", fmt.Sprintf("/api/v1/monitors/%d", id), nil, ownerOpts)
	expectBody(t, deleted, 200, `{"message":"Monitor deleted successfully"}`)
	var checks, alertRows, monitors int
	if err := a.pool.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM check_result WHERE monitor_id = $1),
		(SELECT count(*) FROM alert WHERE monitor_id = $1),
		(SELECT count(*) FROM monitor WHERE id = $1)`, id).Scan(&checks, &alertRows, &monitors); err != nil {
		t.Fatal(err)
	}
	if checks != 0 || alertRows != 0 || monitors != 0 {
		t.Fatalf("after delete: checks=%d alerts=%d monitors=%d", checks, alertRows, monitors)
	}
	expectBody(t, a.do(t, "DELETE", fmt.Sprintf("/api/v1/monitors/%d", id), nil, ownerOpts), 404, cannotDelete)
}

func TestE2EMonitorCreateDefaultsAndForm(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	owner := a.createUser(t, testUser{Email: "defaults@sentinel.test"})
	opts := requestOptions{Token: a.token(t, owner)}

	created := a.do(t, "POST", "/api/v1/monitors", map[string]any{
		"name": "Defaults", "target": "https://example.com", "check_type": nil, "check_config": nil,
	}, opts)
	expectStatus(t, created, 201)
	m := created.object(t)
	if m["check_type"] != "http" || m["frequency"] != float64(60) || fmt.Sprint(m["check_config"]) != "map[]" || m["state"] != "Active" {
		t.Fatalf("defaults = %s", created.body)
	}

	withConfig := a.do(t, "POST", "/api/v1/monitors", `{"name":"Config","target":"https://example.org","check_type":"","check_config":{"timeout":5.0,"expected_status":[200]},"frequency":90}`, opts)
	expectStatus(t, withConfig, 201)
	c := withConfig.object(t)
	if c["check_type"] != "http" || c["frequency"] != float64(90) {
		t.Fatalf("with config = %s", withConfig.body)
	}
	config, _ := json.Marshal(c["check_config"])
	if string(config) != `{"expected_status":[200],"timeout":5}` {
		t.Fatalf("check_config = %s", config)
	}
	stored, err := a.queries.GetMonitor(context.Background(), monitorID(t, withConfig))
	if err != nil || string(stored.CheckConfig) != `{"expected_status":[200],"timeout":5}` {
		t.Fatalf("stored check_config = %s (%v)", stored.CheckConfig, err)
	}

	form := a.do(t, "POST", "/api/v1/monitors", url.Values{"name": {"Form"}, "target": {"https://example.net"}}, opts)
	expectStatus(t, form, 201)
	formFrequency := a.do(t, "POST", "/api/v1/monitors", url.Values{"name": {"Form"}, "target": {"https://example.net"}, "frequency": {"60"}}, opts)
	expectBody(t, formFrequency, 400, `{"statusCode":400,"message":["frequency must be greater than or equal to 10","frequency must be an integer number"],"error":"Bad Request"}`)
}

// The quota holds under concurrent creates: count and insert run in one transaction
// serialized per user by an advisory lock.
func TestE2EMonitorQuotaIsRaceSafe(t *testing.T) {
	a := newTestAPI(t, nil)
	a.truncateTables(t)
	owner := a.createUser(t, testUser{Email: "race@sentinel.test"})
	token := a.token(t, owner)

	const attempts = 18 // under the monitors throttler (20 per window and IP)
	type result struct {
		status int
		err    error
	}
	// The goroutines only report through the channel (tryDo never fails the test); every
	// failure is raised here, on the test goroutine.
	var wg sync.WaitGroup
	results := make(chan result, attempts)
	for i := range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := a.tryDo("POST", "/api/v1/monitors", map[string]any{
				"name": "Race " + strconv.Itoa(i), "target": "https://example.com",
			}, requestOptions{Token: token})
			results <- result{status: resp.status, err: err}
		}()
	}
	wg.Wait()
	close(results)
	var statuses []int
	for r := range results {
		if r.err != nil {
			t.Fatalf("concurrent create: %v", r.err)
		}
		statuses = append(statuses, r.status)
	}
	created := 0
	for _, status := range statuses {
		switch status {
		case 201:
			created++
		case 400:
		default:
			t.Fatalf("unexpected status %d in %v", status, statuses)
		}
	}
	if created != a.cfg.MaxMonitorsPerUser {
		t.Fatalf("created %d monitors concurrently, want %d (%v)", created, a.cfg.MaxMonitorsPerUser, statuses)
	}
	if n := a.monitorCount(t, owner.ID); n != int64(a.cfg.MaxMonitorsPerUser) {
		t.Fatalf("stored %d monitors, want %d", n, a.cfg.MaxMonitorsPerUser)
	}
}

func TestE2EMonitorWritesThrottled(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/v1/monitors"},
		{"PATCH", "/api/v1/monitors/%d"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			a := newTestAPI(t, nil)
			a.truncateTables(t)
			owner := a.createUser(t, testUser{Email: "throttle@sentinel.test"})
			id := a.insertMonitor(t, testMonitor{UserID: owner.ID, Name: "Throttled"})
			path := tc.path
			if strings.Contains(path, "%d") {
				path = fmt.Sprintf(path, id)
			}
			opts := requestOptions{Token: a.token(t, owner)}
			for i := 1; i <= 20; i++ {
				// Failed requests count too: an invalid body keeps the database unchanged.
				resp := a.do(t, tc.method, path, map[string]any{"frequency": 5}, opts)
				expectStatus(t, resp, 400)
			}
			resp := a.do(t, tc.method, path, map[string]any{"frequency": 5}, opts)
			expectBody(t, resp, 429, `{"statusCode":429,"message":"ThrottlerException: Too Many Requests"}`)
			retry, err := strconv.Atoi(resp.header.Get("Retry-After"))
			if err != nil || retry < 1 || retry > 60 {
				t.Fatalf("Retry-After = %q", resp.header.Get("Retry-After"))
			}
			// GET /monitors is not in the monitors throttler.
			expectStatus(t, a.do(t, "GET", "/api/v1/monitors", nil, opts), 200)
		})
	}
}
