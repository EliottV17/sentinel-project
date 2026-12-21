package api

import (
	"context"
	"encoding/json"
	"errors"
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

func TestPublicStatusHandlerFailureIs500(t *testing.T) {
	s := unitServer(t, nil)
	s.status.load = func(context.Context) ([]publicStatus, error) { return nil, errors.New("db down") }
	assertError(t, send(s.Handler(), "GET", "/api/v1/public/status", "", nil), 500, "Internal server error", "")
}
