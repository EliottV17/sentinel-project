package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/EliottV17/sentinel-project/backend/internal/target"
)

// monitorUnitServer is a Server without a database whose JWT lookup returns one active
// user; every case below must be answered before any query runs (a nil pool panics).
func monitorUnitServer(t *testing.T, overrides map[string]string, demo bool) (*Server, map[string]string) {
	t.Helper()
	s := unitServer(t, overrides)
	user := store.User{ID: 7, Email: "unit@example.com", IsActive: true, IsDemo: demo}
	s.lookupUser = func(_ context.Context, email string) (store.User, error) {
		if email != user.Email {
			t.Fatalf("lookup %q", email)
		}
		return user, nil
	}
	token, err := auth.Sign(s.cfg.SecretKey, user.Email, demo, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return s, map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json"}
}

func TestCreateMonitorValidationMessages(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{"unknown property", `{"name":"x","target":"https://example.com","is_public":true}`,
			[]string{"property is_public should not exist"}},
		{"empty body", `{}`, []string{
			"name must be shorter than or equal to 100 characters",
			"name must be longer than or equal to 1 characters",
			"name should not be empty",
			"name must be a string",
			target.Message,
			"target should not be empty",
			"target must be a string",
		}},
		{"frequency below 10", `{"name":"x","target":"https://example.com","frequency":5}`,
			[]string{"frequency must be greater than or equal to 10"}},
		{"frequency not a number", `{"name":"x","target":"https://example.com","frequency":"60"}`,
			[]string{"frequency must be greater than or equal to 10", "frequency must be an integer number"}},
		{"frequency fractional", `{"name":"x","target":"https://example.com","frequency":60.5}`,
			[]string{"frequency must be an integer number"}},
		{"private target", `{"name":"x","target":"http://10.0.0.1/status"}`, []string{target.Message}},
		{"check_config array", `{"name":"x","target":"https://example.com","check_config":[]}`,
			[]string{"check_config must be an object"}},
		{"check_type number", `{"name":"x","target":"https://example.com","check_type":1}`,
			[]string{"check_type must be a string"}},
		{"long name", `{"name":"` + longName + `","target":"https://example.com"}`,
			[]string{"name must be shorter than or equal to 100 characters"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, headers := monitorUnitServer(t, nil, false)
			rec := send(s.Handler(), "POST", "/api/v1/monitors", tc.body, headers)
			want := make([]any, len(tc.want))
			for i, m := range tc.want {
				want[i] = m
			}
			assertError(t, rec, http.StatusBadRequest, want, "Bad Request")
		})
	}
}

var longName = func() string {
	b := make([]byte, 101)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}()

func TestCreateMonitorRulesBeforeQuota(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]string
		demo      bool
		body      string
		want      string
	}{
		{"unknown checker", nil, false, `{"name":"x","target":"https://example.com","check_type":"tcp"}`,
			"Unknown checker type: tcp"},
		{"default frequency is 60", map[string]string{"MIN_MONITOR_FREQUENCY_SECONDS": "61"}, false,
			`{"name":"x","target":"https://example.com"}`, "Monitor frequency cannot be less than 61 seconds"},
		{"null frequency is the default", map[string]string{"MIN_MONITOR_FREQUENCY_SECONDS": "61"}, false,
			`{"name":"x","target":"https://example.com","frequency":null}`, "Monitor frequency cannot be less than 61 seconds"},
		{"regular minimum", map[string]string{"MIN_MONITOR_FREQUENCY_SECONDS": "30", "DEMO_MIN_FREQUENCY_SECONDS": "120"}, false,
			`{"name":"x","target":"https://example.com","frequency":20}`, "Monitor frequency cannot be less than 30 seconds"},
		{"demo minimum", map[string]string{"MIN_MONITOR_FREQUENCY_SECONDS": "30", "DEMO_MIN_FREQUENCY_SECONDS": "120"}, true,
			`{"name":"x","target":"https://example.com","frequency":90}`, "Monitor frequency cannot be less than 120 seconds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, headers := monitorUnitServer(t, tc.overrides, tc.demo)
			rec := send(s.Handler(), "POST", "/api/v1/monitors", tc.body, headers)
			assertError(t, rec, http.StatusBadRequest, tc.want, "Bad Request")
		})
	}
}

func TestMonitorRoutesRejectBadIDsLimitsAndBodiesBeforeQuerying(t *testing.T) {
	cases := []struct {
		method, path, body string
		want               any
	}{
		{"PATCH", "/api/v1/monitors/abc", `{"name":"x"}`, numericStringExpected},
		{"PATCH", "/api/v1/monitors/1", `{"is_public":true}`, []any{"property is_public should not exist"}},
		{"PATCH", "/api/v1/monitors/1", `{"frequency":5,"target":"http://db:5432"}`,
			[]any{target.Message, "frequency must be greater than or equal to 10"}},
		{"DELETE", "/api/v1/monitors/1.5", "", numericStringExpected},
		{"GET", "/api/v1/monitors/x/history", "", numericStringExpected},
		{"GET", "/api/v1/monitors/1/history?limit=abc", "", numericStringExpected},
		{"GET", "/api/v1/monitors/1/history?limit=-1", "", numericStringExpected},
		{"GET", "/api/v1/monitors/1/alerts?limit=-5", "", numericStringExpected},
		{"GET", "/api/v1/monitors/x/alerts", "", numericStringExpected},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			s, headers := monitorUnitServer(t, nil, false)
			rec := send(s.Handler(), tc.method, tc.path, tc.body, headers)
			assertError(t, rec, http.StatusBadRequest, tc.want, "Bad Request")
		})
	}
}

func TestMonitorResponseShape(t *testing.T) {
	created := time.Date(2026, 10, 1, 12, 0, 0, 123456000, time.UTC)
	checked := created.Add(time.Second)
	state := "healthy"
	cases := []struct {
		name string
		m    store.Monitor
		want string
	}{
		{"null config and state", store.Monitor{ID: 1, Name: "n", Target: "https://example.com", Frequency: 60,
			State: "Active", CreatedAt: created, CheckType: "http", UserID: 3},
			`{"id":1,"name":"n","target":"https://example.com","check_type":"http","check_config":{},"frequency":60,` +
				`"state":"Active","last_state":null,"last_checked_at":null,"consecutive_failures":0,` +
				`"created_at":"2026-10-01T12:00:00.123Z","user_id":3}`},
		{"stored config", store.Monitor{ID: 2, Name: "n", Target: "https://example.com", Frequency: 90,
			State: "Active", CreatedAt: created, CheckType: "http", CheckConfig: []byte(`{ "timeout": 5, "a": [1, 2] }`),
			LastState: &state, LastCheckedAt: &checked, ConsecutiveFailures: 2, UserID: 3, IsPublic: true},
			`{"id":2,"name":"n","target":"https://example.com","check_type":"http","check_config":{"timeout":5,"a":[1,2]},"frequency":90,` +
				`"state":"Active","last_state":"healthy","last_checked_at":"2026-10-01T12:00:01.123Z","consecutive_failures":2,` +
				`"created_at":"2026-10-01T12:00:00.123Z","user_id":3}`},
		{"json null config", store.Monitor{ID: 3, CreatedAt: created, CheckConfig: []byte("null")},
			`{"id":3,"name":"","target":"","check_type":"","check_config":{},"frequency":0,"state":"","last_state":null,` +
				`"last_checked_at":null,"consecutive_failures":0,"created_at":"2026-10-01T12:00:00.123Z","user_id":0}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := jsonMarshal(monitorResponse(tc.m))
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tc.want {
				t.Fatalf("got  %s\nwant %s", data, tc.want)
			}
		})
	}
}

func TestCheckConfigJSONMatchesJSONStringify(t *testing.T) {
	body, err := parseJSONBody([]byte(`{"check_config":{"timeout":5.0,"big":1e2,"nested":{"x":"<a>"},"list":[1.50,true,null]}}`))
	if err != nil {
		t.Fatal(err)
	}
	value, _ := body.get("check_config")
	data, err := checkConfigJSON(value)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"big":100,"list":[1.5,true,null],"nested":{"x":"<a>"},"timeout":5}`
	if string(data) != want {
		t.Fatalf("got %s, want %s", data, want)
	}
	if data, _ := checkConfigJSON(nil); string(data) != `{}` {
		t.Fatalf("absent config = %s, want {}", data)
	}
}

func TestHistoryAndAlertResponseShape(t *testing.T) {
	created := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	code := int32(200)
	latency := 150.0
	check := checkResultResponse(store.CheckResult{ID: 1, MonitorID: 2, State: "healthy", StatusCode: &code,
		LatencyMs: &latency, ResponseSample: ptrTo("ignored"), CreatedAt: created})
	data, _ := jsonMarshal(check)
	want := `{"id":1,"monitor_id":2,"state":"healthy","status_code":200,"latency_ms":150,"error_message":null,"created_at":"2026-10-01T12:00:00.000Z"}`
	if string(data) != want {
		t.Fatalf("check = %s, want %s", data, want)
	}
	data, _ = jsonMarshal(alertResponse(store.Alert{ID: 4, MonitorID: 2, AlertType: "down", Message: "m", CreatedAt: created}))
	want = `{"id":4,"monitor_id":2,"alert_type":"down","message":"m","created_at":"2026-10-01T12:00:00.000Z"}`
	if string(data) != want {
		t.Fatalf("alert = %s, want %s", data, want)
	}
}

func ptrTo[T any](v T) *T { return &v }
