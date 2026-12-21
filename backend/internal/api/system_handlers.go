package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/store"
)

// GET /
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"message": "Sentinel API está en línea y vigilando"})
}

// GET /api/v1/health: database readiness.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.ping(ctx); err != nil {
		slog.Warn("health check: database ping failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "Database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GET /api/v1/public/status: cached public monitor status.
func (s *Server) handlePublicStatus(w http.ResponseWriter, r *http.Request) {
	rows, err := s.status.get(r.Context())
	if err != nil {
		// The caller's context ended (client gone or its deadline passed): not a database
		// failure, nothing to log or answer. A timed-out shared query still is an error,
		// because then the request context itself is not done.
		if ctxErr := r.Context().Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return
		}
		writeInternalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

type publicStatus struct {
	Name             string             `json:"name"`
	LastState        *string            `json:"last_state"`
	UptimePercentage *float64           `json:"uptime_percentage"`
	LastCheckedAt    *Timestamp         `json:"last_checked_at"`
	CheckSummary     publicCheckSummary `json:"check_summary"`
}

type publicCheckSummary struct {
	WindowHours   float64    `json:"window_hours"`
	TotalChecks   int64      `json:"total_checks"`
	HealthyChecks int64      `json:"healthy_checks"`
	WindowStart   Timestamp  `json:"window_start"`
	WindowEnd     Timestamp  `json:"window_end"`
	FirstCheckAt  *Timestamp `json:"first_check_at"`
	LastCheckAt   *Timestamp `json:"last_check_at"`
}

func (s *Server) loadPublicStatus(ctx context.Context) ([]publicStatus, error) {
	rows, err := s.queries.ListPublicStatus(ctx, s.cfg.StatusUptimeWindowHours)
	if err != nil {
		return nil, err
	}
	return publicStatusRows(rows, s.cfg.StatusUptimeWindowHours), nil
}

// publicStatusRows maps query rows to the response; uptime is healthy*100/total, or null
// without checks in the window.
func publicStatusRows(rows []store.ListPublicStatusRow, windowHours float64) []publicStatus {
	result := make([]publicStatus, 0, len(rows))
	for _, row := range rows {
		var uptime *float64
		if row.TotalChecks > 0 {
			value := float64(row.HealthyChecks) * 100 / float64(row.TotalChecks)
			uptime = &value
		}
		result = append(result, publicStatus{
			Name:             row.Name,
			LastState:        row.LastState,
			UptimePercentage: uptime,
			LastCheckedAt:    timestampPtr(row.LastCheckedAt),
			CheckSummary: publicCheckSummary{
				WindowHours:   windowHours,
				TotalChecks:   row.TotalChecks,
				HealthyChecks: row.HealthyChecks,
				WindowStart:   Timestamp(row.WindowStart),
				WindowEnd:     Timestamp(row.WindowEnd),
				FirstCheckAt:  timestampPtr(row.FirstCheckAt),
				LastCheckAt:   timestampPtr(row.LastCheckAt),
			},
		})
	}
	return result
}

// statusLoadTimeout bounds a shared query so one stuck caller cannot pin the cache.
const statusLoadTimeout = 10 * time.Second

// statusCache keeps the last result for ttl; concurrent callers during a refresh wait
// for the single in-flight query. Errors are not cached.
type statusCache struct {
	ttl  time.Duration
	now  func() time.Time
	load func(ctx context.Context) ([]publicStatus, error)

	mu       sync.Mutex
	rows     []publicStatus
	expires  time.Time
	valid    bool
	inFlight *statusCall
}

type statusCall struct {
	done chan struct{}
	rows []publicStatus
	err  error
}

func (c *statusCache) get(ctx context.Context) ([]publicStatus, error) {
	c.mu.Lock()
	if c.valid && c.now().Before(c.expires) {
		rows := c.rows
		c.mu.Unlock()
		return rows, nil
	}
	call := c.inFlight
	if call == nil {
		call = &statusCall{done: make(chan struct{})}
		c.inFlight = call
		go c.refresh(context.WithoutCancel(ctx), call)
	}
	c.mu.Unlock()

	select {
	case <-call.done:
		return call.rows, call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *statusCache) refresh(ctx context.Context, call *statusCall) {
	ctx, cancel := context.WithTimeout(ctx, statusLoadTimeout)
	defer cancel()
	rows, err := c.load(ctx)

	c.mu.Lock()
	if err == nil {
		c.rows, c.expires, c.valid = rows, c.now().Add(c.ttl), true
	}
	c.inFlight = nil
	c.mu.Unlock()

	call.rows, call.err = rows, err
	close(call.done)
}
