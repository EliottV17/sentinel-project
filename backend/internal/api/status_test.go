package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/store"
)

func TestPublicStatusRowsJSON(t *testing.T) {
	end := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	checked := end.Add(-time.Minute)
	first, last := end.Add(-2*time.Minute), end.Add(-time.Minute)
	healthy := "healthy"
	rows := []store.ListPublicStatusRow{
		{Name: "full", LastState: &healthy, LastCheckedAt: &checked, TotalChecks: 2, HealthyChecks: 2,
			WindowStart: end.Add(-24 * time.Hour), WindowEnd: end, FirstCheckAt: &first, LastCheckAt: &last},
		{Name: "half", TotalChecks: 2, HealthyChecks: 1, WindowStart: end.Add(-24 * time.Hour), WindowEnd: end},
		{Name: "third", TotalChecks: 3, HealthyChecks: 1, WindowStart: end.Add(-24 * time.Hour), WindowEnd: end},
		{Name: "down", TotalChecks: 1, HealthyChecks: 0, WindowStart: end.Add(-24 * time.Hour), WindowEnd: end},
		{Name: "never", WindowStart: end.Add(-24 * time.Hour), WindowEnd: end},
	}
	data, err := json.Marshal(publicStatusRows(rows, 24))
	if err != nil {
		t.Fatal(err)
	}
	want := `[` +
		`{"name":"full","last_state":"healthy","uptime_percentage":100,"last_checked_at":"2026-10-01T11:59:00.000Z","check_summary":{"window_hours":24,"total_checks":2,"healthy_checks":2,"window_start":"2026-09-30T12:00:00.000Z","window_end":"2026-10-01T12:00:00.000Z","first_check_at":"2026-10-01T11:58:00.000Z","last_check_at":"2026-10-01T11:59:00.000Z"}},` +
		`{"name":"half","last_state":null,"uptime_percentage":50,"last_checked_at":null,"check_summary":{"window_hours":24,"total_checks":2,"healthy_checks":1,"window_start":"2026-09-30T12:00:00.000Z","window_end":"2026-10-01T12:00:00.000Z","first_check_at":null,"last_check_at":null}},` +
		`{"name":"third","last_state":null,"uptime_percentage":33.333333333333336,"last_checked_at":null,"check_summary":{"window_hours":24,"total_checks":3,"healthy_checks":1,"window_start":"2026-09-30T12:00:00.000Z","window_end":"2026-10-01T12:00:00.000Z","first_check_at":null,"last_check_at":null}},` +
		`{"name":"down","last_state":null,"uptime_percentage":0,"last_checked_at":null,"check_summary":{"window_hours":24,"total_checks":1,"healthy_checks":0,"window_start":"2026-09-30T12:00:00.000Z","window_end":"2026-10-01T12:00:00.000Z","first_check_at":null,"last_check_at":null}},` +
		`{"name":"never","last_state":null,"uptime_percentage":null,"last_checked_at":null,"check_summary":{"window_hours":24,"total_checks":0,"healthy_checks":0,"window_start":"2026-09-30T12:00:00.000Z","window_end":"2026-10-01T12:00:00.000Z","first_check_at":null,"last_check_at":null}}` +
		`]`
	if string(data) != want {
		t.Fatalf("json =\n%s\nwant\n%s", data, want)
	}
	if data, _ := json.Marshal(publicStatusRows(nil, 24)); string(data) != `[]` {
		t.Fatalf("empty = %s", data)
	}
}

func TestStatusCacheTTL(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	var calls atomic.Int32
	cache := &statusCache{ttl: 30 * time.Second, now: func() time.Time { return now }}
	cache.load = func(context.Context) ([]publicStatus, error) {
		n := calls.Add(1)
		return []publicStatus{{Name: string(rune('a' + n - 1))}}, nil
	}
	get := func() string {
		rows, err := cache.get(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return rows[0].Name
	}
	if get() != "a" || get() != "a" {
		t.Fatal("second call within TTL should be cached")
	}
	now = now.Add(29 * time.Second)
	if get() != "a" {
		t.Fatal("cached until TTL")
	}
	now = now.Add(time.Second + time.Millisecond)
	if get() != "b" || calls.Load() != 2 {
		t.Fatalf("refresh after TTL: calls=%d", calls.Load())
	}
}

func TestStatusCacheErrorsAreNotCached(t *testing.T) {
	fail := true
	cache := &statusCache{ttl: time.Minute, now: time.Now}
	cache.load = func(context.Context) ([]publicStatus, error) {
		if fail {
			return nil, errors.New("db down")
		}
		return []publicStatus{}, nil
	}
	if _, err := cache.get(context.Background()); err == nil {
		t.Fatal("want error")
	}
	fail = false
	if rows, err := cache.get(context.Background()); err != nil || rows == nil {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
}

func TestStatusCacheConcurrentCallersShareOneQuery(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	cache := &statusCache{ttl: time.Minute, now: time.Now}
	cache.load = func(context.Context) ([]publicStatus, error) {
		calls.Add(1)
		<-release
		return []publicStatus{{Name: "x"}}, nil
	}
	var wg sync.WaitGroup
	var started sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		started.Add(1)
		go func() {
			defer wg.Done()
			started.Done()
			rows, err := cache.get(context.Background())
			if err == nil && (len(rows) != 1 || rows[0].Name != "x") {
				err = errors.New("unexpected rows")
			}
			errs <- err
		}()
	}
	started.Wait()
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("loads = %d, want 1", calls.Load())
	}
}

// captureLogs redirects the default slog logger to a buffer for the test.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func TestHealthLogsPingErrorAtWarn(t *testing.T) {
	logs := captureLogs(t)
	s := unitServer(t, nil)
	s.ping = func(context.Context) error { return errors.New("dial tcp: connection refused") }
	assertError(t, send(s.Handler(), "GET", "/api/v1/health", "", nil), 503, "Database unavailable", "Service Unavailable")
	out := logs.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "dial tcp: connection refused") {
		t.Fatalf("log = %q, want a WARN entry with the ping error", out)
	}
}

func TestPublicStatusClientGoneIsNotAnError(t *testing.T) {
	for name, ctx := range map[string]func() (context.Context, context.CancelFunc){
		"canceled": func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		},
		"deadline": func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		},
	} {
		t.Run(name, func(t *testing.T) {
			logs := captureLogs(t)
			s := unitServer(t, nil)
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			s.status.load = func(context.Context) ([]publicStatus, error) {
				<-release
				return []publicStatus{}, nil
			}
			reqCtx, cancel := ctx()
			defer cancel()
			req := httptest.NewRequest("GET", "/api/v1/public/status", nil).WithContext(reqCtx)
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)
			if rec.Body.Len() != 0 {
				t.Fatalf("body = %q, want nothing written for a gone client", rec.Body.String())
			}
			if out := logs.String(); strings.Contains(out, "level=ERROR") {
				t.Fatalf("log = %q, want no ERROR entry", out)
			}
		})
	}
}

func TestPublicStatusLoadTimeoutIsStillAnError(t *testing.T) {
	logs := captureLogs(t)
	s := unitServer(t, nil)
	s.status.load = func(context.Context) ([]publicStatus, error) { return nil, context.DeadlineExceeded }
	assertError(t, send(s.Handler(), "GET", "/api/v1/public/status", "", nil), 500, "Internal server error", "")
	if !strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("log = %q, want an ERROR entry when the query itself times out", logs.String())
	}
}

func TestPublicStatusHandlerFailureIs500(t *testing.T) {
	s := unitServer(t, nil)
	s.status.load = func(context.Context) ([]publicStatus, error) { return nil, errors.New("db down") }
	assertError(t, send(s.Handler(), "GET", "/api/v1/public/status", "", nil), 500, "Internal server error", "")
}
