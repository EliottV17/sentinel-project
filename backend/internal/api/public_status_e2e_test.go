//go:build e2e

package api

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

type statusFixture struct {
	names          map[string]string
	ids            map[string]int32
	emptyCheckedAt time.Time
	staleCheckedAt time.Time
}

// seedPublicStatus ports the fixtures of sentinel-api/test/public-status.e2e-spec.ts.
func seedPublicStatus(t *testing.T, a *testAPI) statusFixture {
	t.Helper()
	a.truncateTables(t)
	owner := a.createUser(t, testUser{Email: "status-fixture@sentinel.test"})
	demo := a.createUser(t, testUser{Email: "demo-fixture@sentinel.test", Demo: true})

	now := time.Now().UTC().Truncate(time.Millisecond)
	f := statusFixture{
		names:          map[string]string{},
		ids:            map[string]int32{},
		emptyCheckedAt: now.Add(-3 * time.Minute),
		staleCheckedAt: now.Add(-25 * time.Hour),
	}
	for _, key := range []string{"healthy", "mixed", "empty", "bounded", "stale", "never", "private", "inactive", "demo"} {
		f.names[key] = "status-" + key
	}
	recent := now.Add(-time.Minute)
	monitors := []struct {
		key           string
		public        bool
		state         string
		lastState     *string
		lastCheckedAt *time.Time
		userID        int32
	}{
		{"healthy", true, "Active", ptr("healthy"), &recent, owner.ID},
		{"mixed", true, "Active", ptr("unhealthy"), &recent, owner.ID},
		{"empty", true, "Active", ptr("healthy"), &f.emptyCheckedAt, owner.ID},
		{"bounded", true, "Active", ptr("unhealthy"), &recent, owner.ID},
		{"stale", true, "Active", ptr("healthy"), &f.staleCheckedAt, owner.ID},
		{"never", true, "Active", nil, nil, owner.ID},
		{"private", false, "Active", ptr("healthy"), &recent, owner.ID},
		{"inactive", true, "Paused", ptr("healthy"), &recent, owner.ID},
		{"demo", true, "Active", ptr("healthy"), &recent, demo.ID},
	}
	for _, m := range monitors {
		f.ids[m.key] = a.insertMonitor(t, testMonitor{
			UserID: m.userID, Name: f.names[m.key], State: m.state, IsPublic: m.public,
			LastState: m.lastState, LastCheckedAt: m.lastCheckedAt,
		})
	}
	a.insertCheck(t, f.ids["healthy"], "healthy", now.Add(-time.Minute))
	a.insertCheck(t, f.ids["healthy"], "healthy", now.Add(-2*time.Minute))
	a.insertCheck(t, f.ids["mixed"], "healthy", now.Add(-2*time.Minute))
	a.insertCheck(t, f.ids["mixed"], "unhealthy", now.Add(-time.Minute))
	a.insertCheck(t, f.ids["bounded"], "unhealthy", now.Add(-time.Minute))
	a.insertCheck(t, f.ids["bounded"], "healthy", now.Add(-25*time.Hour))
	a.insertCheck(t, f.ids["bounded"], "healthy", now.Add(time.Minute))
	a.insertCheck(t, f.ids["stale"], "healthy", now.Add(-25*time.Hour))
	a.insertCheck(t, f.ids["demo"], "healthy", now.Add(-time.Minute))
	return f
}

func statusByName(t *testing.T, rows []any) map[string]map[string]any {
	t.Helper()
	byName := map[string]map[string]any{}
	for _, row := range rows {
		object := row.(map[string]any)
		byName[object["name"].(string)] = object
	}
	return byName
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func parseISO(t *testing.T, value any) time.Time {
	t.Helper()
	s, ok := value.(string)
	if !ok || !strings.HasSuffix(s, "Z") || len(s) != len("2026-10-01T12:00:00.000Z") {
		t.Fatalf("%#v is not a UTC millisecond ISO string", value)
	}
	parsed, err := time.Parse(timestampLayout, s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return parsed
}

func TestE2EPublicStatusShapeFilteringAndUptime(t *testing.T) {
	a := newTestAPI(t, nil)
	f := seedPublicStatus(t, a)

	resp := a.do(t, "GET", "/api/v1/public/status", nil)
	if resp.status != 200 || !strings.HasPrefix(resp.header.Get("Content-Type"), "application/json") {
		t.Fatalf("status = %d %q", resp.status, resp.header.Get("Content-Type"))
	}
	rows := resp.array(t)
	byName := statusByName(t, rows)
	for _, hidden := range []string{"private", "inactive", "demo"} {
		if _, ok := byName[f.names[hidden]]; ok {
			t.Fatalf("%s monitor is listed", hidden)
		}
	}
	var names []string
	for _, row := range rows {
		object := row.(map[string]any)
		names = append(names, object["name"].(string))
		if keys := sortedKeys(object); !reflect.DeepEqual(keys, []string{"check_summary", "last_checked_at", "last_state", "name", "uptime_percentage"}) {
			t.Fatalf("row keys = %v", keys)
		}
		summary := object["check_summary"].(map[string]any)
		if keys := sortedKeys(summary); !reflect.DeepEqual(keys, []string{"first_check_at", "healthy_checks", "last_check_at", "total_checks", "window_end", "window_hours", "window_start"}) {
			t.Fatalf("check_summary keys = %v", keys)
		}
	}
	if !sort.StringsAreSorted(names) || len(names) != 6 {
		t.Fatalf("names = %v, want 6 sorted", names)
	}
	if strings.Contains(strings.ToLower(string(resp.body)), "target") || strings.Contains(string(resp.body), "user_id") ||
		strings.Contains(string(resp.body), "check_config") || strings.Contains(string(resp.body), "monitor_id") {
		t.Fatalf("response leaks private fields: %s", resp.body)
	}

	healthy := byName[f.names["healthy"]]
	summary := healthy["check_summary"].(map[string]any)
	if healthy["last_state"] != "healthy" || healthy["uptime_percentage"] != float64(100) ||
		summary["window_hours"] != float64(24) || summary["total_checks"] != float64(2) || summary["healthy_checks"] != float64(2) {
		t.Fatalf("healthy = %v", healthy)
	}
	parseISO(t, healthy["last_checked_at"])
	windowStart, windowEnd := parseISO(t, summary["window_start"]), parseISO(t, summary["window_end"])
	if !windowStart.Before(windowEnd) || windowEnd.Sub(windowStart) != 24*time.Hour {
		t.Fatalf("window = %v..%v", windowStart, windowEnd)
	}
	if d := time.Since(windowEnd); d < -time.Minute || d > time.Minute {
		t.Fatalf("window_end %v is not now in UTC", windowEnd)
	}
	if !parseISO(t, summary["first_check_at"]).Before(parseISO(t, summary["last_check_at"])) {
		t.Fatalf("first/last = %v / %v", summary["first_check_at"], summary["last_check_at"])
	}

	if v := byName[f.names["mixed"]]["uptime_percentage"]; v != float64(50) {
		t.Fatalf("mixed uptime = %v", v)
	}
	if v := byName[f.names["bounded"]]["uptime_percentage"]; v != float64(0) {
		t.Fatalf("bounded uptime = %v (window must exclude older and future checks)", v)
	}
	empty := byName[f.names["empty"]]
	if empty["uptime_percentage"] != nil || empty["last_checked_at"] != f.emptyCheckedAt.Format(timestampLayout) {
		t.Fatalf("empty = %v", empty)
	}
	stale := byName[f.names["stale"]]
	if stale["uptime_percentage"] != nil || stale["last_checked_at"] != f.staleCheckedAt.Format(timestampLayout) {
		t.Fatalf("stale = %v", stale)
	}

	// A public monitor without checks in the window: null uptime and null first/last checks.
	never := byName[f.names["never"]]
	neverSummary := never["check_summary"].(map[string]any)
	if never["uptime_percentage"] != nil || never["last_checked_at"] != nil || never["last_state"] != nil ||
		neverSummary["total_checks"] != float64(0) || neverSummary["healthy_checks"] != float64(0) ||
		neverSummary["first_check_at"] != nil || neverSummary["last_check_at"] != nil ||
		neverSummary["window_hours"] != float64(24) {
		t.Fatalf("never = %v", never)
	}
	parseISO(t, neverSummary["window_start"])
	parseISO(t, neverSummary["window_end"])
}

func TestE2EPublicStatusIgnoresSessionTimeZone(t *testing.T) {
	// created_at holds UTC wall time; a session TimeZone west of UTC used to push recent
	// checks into the "future" and out of the window.
	a := newTestAPIWithPool(t, openTestPool(t, "America/Los_Angeles"), nil)
	f := seedPublicStatus(t, a)
	byName := statusByName(t, a.do(t, "GET", "/api/v1/public/status", nil).array(t))
	healthy := byName[f.names["healthy"]]
	summary := healthy["check_summary"].(map[string]any)
	if healthy["uptime_percentage"] != float64(100) || summary["total_checks"] != float64(2) {
		t.Fatalf("healthy under America/Los_Angeles = %v", healthy)
	}
	if d := time.Since(parseISO(t, summary["window_end"])); d < -time.Minute || d > time.Minute {
		t.Fatalf("window_end %v is not now in UTC", summary["window_end"])
	}
	if v := byName[f.names["bounded"]]["uptime_percentage"]; v != float64(0) {
		t.Fatalf("bounded uptime = %v", v)
	}
}

func TestE2EPublicStatusCacheTTL(t *testing.T) {
	a := newTestAPI(t, nil)
	f := seedPublicStatus(t, a)
	clock := time.Now()
	a.server.status.now = func() time.Time { return clock }

	uptime := func() any {
		resp := a.do(t, "GET", "/api/v1/public/status", nil)
		if resp.status != 200 {
			t.Fatalf("status = %d", resp.status)
		}
		return statusByName(t, resp.array(t))[f.names["healthy"]]["uptime_percentage"]
	}
	if first := uptime(); first != float64(100) {
		t.Fatalf("first = %v", first)
	}
	// A few seconds in the past: the window ends at the database clock, which may lag
	// this process slightly.
	a.insertCheck(t, f.ids["healthy"], "unhealthy", time.Now().UTC().Add(-5*time.Second))
	if cached := uptime(); cached != float64(100) {
		t.Fatalf("cached = %v, want 100 until the TTL expires", cached)
	}
	clock = clock.Add(a.cfg.StatusCacheTTL + time.Millisecond)
	refreshed, ok := uptime().(float64)
	if !ok || refreshed >= 100 {
		t.Fatalf("refreshed = %v, want < 100", refreshed)
	}
}

func TestE2EPublicStatusPollingDoesNotHitDefaultLimit(t *testing.T) {
	a := newTestAPI(t, nil)
	for i := 0; i < 35; i++ {
		if resp := a.do(t, "GET", "/api/v1/public/status", nil); resp.status != 200 {
			t.Fatalf("poll %d = %d %s", i+1, resp.status, resp.body)
		}
	}
}
