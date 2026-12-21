package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
)

// unitConfig is a configuration for tests that never reach a database.
func unitConfig(t *testing.T, overrides map[string]string) config.Config {
	t.Helper()
	values := map[string]string{"DATABASE_URL": "postgres://unit/unit_test_db", "SECRET_KEY": "unit-secret"}
	for k, v := range overrides {
		values[k] = v
	}
	cfg, err := config.Load(func(key string) string { return values[key] })
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	return cfg
}

// unitServer builds a Server without a pool; database-backed hooks are replaced by fakes.
func unitServer(t *testing.T, overrides map[string]string) *Server {
	t.Helper()
	s := newServer(unitConfig(t, overrides), nil)
	s.ping = func(context.Context) error { return nil }
	s.lookupUser = func(context.Context, string) (store.User, error) {
		t.Fatalf("unexpected user lookup")
		return store.User{}, nil
	}
	s.status.load = func(context.Context) ([]publicStatus, error) { return []publicStatus{}, nil }
	return s
}

func send(h http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response %q is not a JSON object: %v", rec.Body.String(), err)
	}
	return body
}

// assertError checks a Nest-style error body {"statusCode","message","error"} exactly.
func assertError(t *testing.T, rec *httptest.ResponseRecorder, status int, message any, errorText string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (body %s)", rec.Code, status, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content-type = %q, want application/json", ct)
	}
	want := map[string]any{"statusCode": float64(status), "message": message}
	if errorText != "" {
		want["error"] = errorText
	}
	wantJSON, _ := json.Marshal(want)
	var got, wantValue any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	_ = json.Unmarshal(wantJSON, &wantValue)
	gotJSON, _ := json.Marshal(got)
	normalized, _ := json.Marshal(wantValue)
	if string(gotJSON) != string(normalized) {
		t.Fatalf("body = %s, want %s", rec.Body.String(), normalized)
	}
}
