package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/EliottV17/sentinel-project/backend/internal/target"
	"github.com/jackc/pgx/v5"
)

// Monitor handlers (task T4), a port of sentinel-api/src/monitors. Every route runs
// behind authenticate (currentUser(r)); POST and PATCH are throttled ("monitors" 20/60 s).

const (
	defaultCheckType        = "http"
	defaultMonitorFrequency = 60
	defaultHistoryLimit     = 50
	defaultAlertsLimit      = 20

	monitorNotFoundForUpdate = "Monitor not found or you do not have permission to modify it."
	monitorNotFoundForDelete = "Monitor not found or you don't have permission to delete it"
	monitorNotFound          = "Monitor no encontrado"
	monitorHistoryForbidden  = "No tienes permiso para ver el historial de este monitor"
)

// validCheckTypes are the checkers the worker registers (backend/internal/checker).
var validCheckTypes = map[string]bool{"http": true}

// monitorBodyFields are the CreateMonitorDto/UpdateMonitorDto properties, in order.
var monitorBodyFields = []string{"name", "target", "check_type", "check_config", "frequency"}

// validateMonitorBody runs the CreateMonitorDto (create) or UpdateMonitorDto rules.
func validateMonitorBody(body *requestBody, create bool) *validation {
	v := validate(body, monitorBodyFields...)
	validTarget := check(target.Valid, target.Message)
	if create {
		v.required("name", isString(), notEmpty(), minLength(1), maxLength(100))
		v.required("target", isString(), notEmpty(), validTarget)
	} else {
		v.optional("name", isString(), minLength(1), maxLength(100))
		v.optional("target", isString(), validTarget)
	}
	v.optional("check_type", isString())
	v.optional("check_config", isObject())
	v.optional("frequency", isInt(), minValue(10, "frequency must be greater than or equal to 10"))
	return v
}

// sent returns a validated property; a JSON null counts as absent.
func sent(body *requestBody, key string) (any, bool) {
	value, present := body.get(key)
	return value, present && value != nil
}

// sentString returns a validated string property that was sent and is not null.
func sentString(body *requestBody, key string) *string {
	if _, ok := sent(body, key); !ok {
		return nil
	}
	s, _ := stringValue(body, key)
	return &s
}

// errIntegerOverflow mirrors Prisma refusing a number that does not fit an INT4 column
// (Nest answered 500).
var errIntegerOverflow = errors.New("integer value does not fit an INT4 column")

// frequencyValue is a validated frequency (an integer ≥ 10, possibly above INT4).
func frequencyValue(body *requestBody) float64 {
	value, _ := body.get("frequency")
	n, _ := numberOf(value)
	return n
}

func toInt32(n float64) (int32, error) {
	if n > math.MaxInt32 || n < math.MinInt32 {
		return 0, errIntegerOverflow
	}
	return int32(n), nil
}

// minFrequency is the per-account minimum check interval.
func (s *Server) minFrequency(user store.User) int {
	if user.IsDemo {
		return s.cfg.DemoMinFrequency
	}
	return s.cfg.MinFrequency
}

// maxMonitors is the per-account monitor quota.
func (s *Server) maxMonitors(user store.User) int {
	if user.IsDemo {
		return s.cfg.DemoMaxMonitors
	}
	return s.cfg.MaxMonitorsPerUser
}

func frequencyTooLow(w http.ResponseWriter, minimum int) {
	writeError(w, http.StatusBadRequest, fmt.Sprintf("Monitor frequency cannot be less than %d seconds", minimum))
}

// checkConfigJSON encodes a validated check_config like JSON.stringify of the parsed
// body (numbers normalized: 5.0 → 5, 1e2 → 100); absent or null is {}. Object keys
// come out sorted, not in body order.
func checkConfigJSON(value any) ([]byte, error) {
	if value == nil {
		return []byte(`{}`), nil
	}
	return jsonMarshal(normalizeNumbers(value))
}

func normalizeNumbers(value any) any {
	switch v := value.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			return v
		}
		return f
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = normalizeNumbers(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = normalizeNumbers(item)
		}
		return out
	default:
		return value
	}
}

// ---- Responses ----

type monitorJSON struct {
	ID                  int32           `json:"id"`
	Name                string          `json:"name"`
	Target              string          `json:"target"`
	CheckType           string          `json:"check_type"`
	CheckConfig         json.RawMessage `json:"check_config"`
	Frequency           int32           `json:"frequency"`
	State               string          `json:"state"`
	LastState           *string         `json:"last_state"`
	LastCheckedAt       *Timestamp      `json:"last_checked_at"`
	ConsecutiveFailures int32           `json:"consecutive_failures"`
	CreatedAt           Timestamp       `json:"created_at"`
	UserID              int32           `json:"user_id"`
}

// monitorResponse is MonitorResponseDto.fromEntity: check_config {} when null.
func monitorResponse(m store.Monitor) monitorJSON {
	config := json.RawMessage(`{}`)
	if trimmed := bytes.TrimSpace(m.CheckConfig); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && json.Valid(trimmed) {
		var compact bytes.Buffer
		if err := json.Compact(&compact, trimmed); err == nil {
			config = compact.Bytes()
		}
	}
	return monitorJSON{
		ID: m.ID, Name: m.Name, Target: m.Target, CheckType: m.CheckType, CheckConfig: config,
		Frequency: m.Frequency, State: m.State, LastState: m.LastState, LastCheckedAt: timestampPtr(m.LastCheckedAt),
		ConsecutiveFailures: m.ConsecutiveFailures, CreatedAt: Timestamp(m.CreatedAt), UserID: m.UserID,
	}
}

type checkResultJSON struct {
	ID           int32     `json:"id"`
	MonitorID    int32     `json:"monitor_id"`
	State        string    `json:"state"`
	StatusCode   *int32    `json:"status_code"`
	LatencyMs    *float64  `json:"latency_ms"`
	ErrorMessage *string   `json:"error_message"`
	CreatedAt    Timestamp `json:"created_at"`
}

func checkResultResponse(c store.CheckResult) checkResultJSON {
	return checkResultJSON{
		ID: c.ID, MonitorID: c.MonitorID, State: c.State, StatusCode: c.StatusCode,
		LatencyMs: c.LatencyMs, ErrorMessage: c.ErrorMessage, CreatedAt: Timestamp(c.CreatedAt),
	}
}

type alertJSON struct {
	ID        int32     `json:"id"`
	MonitorID int32     `json:"monitor_id"`
	AlertType string    `json:"alert_type"`
	Message   string    `json:"message"`
	CreatedAt Timestamp `json:"created_at"`
}

func alertResponse(a store.Alert) alertJSON {
	return alertJSON{ID: a.ID, MonitorID: a.MonitorID, AlertType: a.AlertType, Message: a.Message, CreatedAt: Timestamp(a.CreatedAt)}
}

// ---- Handlers ----

// POST /api/v1/monitors
func (s *Server) handleCreateMonitor(w http.ResponseWriter, r *http.Request) {
	body := bodyFrom(r)
	if v := validateMonitorBody(body, true); v.failed() {
		writeValidationErrors(w, v.messages)
		return
	}
	user := currentUser(r)

	checkType := defaultCheckType
	if sentType := sentString(body, "check_type"); sentType != nil && *sentType != "" { // dto.check_type || 'http'
		checkType = *sentType
	}
	if !validCheckTypes[checkType] {
		writeError(w, http.StatusBadRequest, "Unknown checker type: "+checkType)
		return
	}

	frequency := float64(defaultMonitorFrequency)
	if _, ok := sent(body, "frequency"); ok {
		frequency = frequencyValue(body)
	}
	if minimum := s.minFrequency(user); frequency < float64(minimum) {
		frequencyTooLow(w, minimum)
		return
	}

	configValue, _ := sent(body, "check_config")
	config, err := checkConfigJSON(configValue)
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	name, _ := stringValue(body, "name")
	targetURL, _ := stringValue(body, "target")

	monitor, limitReached, err := s.createMonitorWithinQuota(r.Context(), user, func() (store.CreateMonitorParams, error) {
		freq, err := toInt32(frequency)
		return store.CreateMonitorParams{
			Name: name, Target: targetURL, Frequency: freq, CheckType: checkType, CheckConfig: config, UserID: user.ID,
		}, err
	})
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	if limitReached {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Monitor limit reached. Maximum allowed: %d monitors", s.maxMonitors(user)))
		return
	}
	writeJSON(w, http.StatusCreated, monitorResponse(monitor))
}

// monitorQuotaLock is the advisory-lock class ("SENT") of the per-user quota lock; the
// second key is the user id.
const monitorQuotaLock int32 = 0x53454e54

// createMonitorWithinQuota counts the user's monitors and inserts the new one in one
// transaction holding a per-user advisory lock, so concurrent creates cannot exceed the
// quota. params is built after the quota check (an INT4 overflow is a 500 after the
// count, like Prisma).
func (s *Server) createMonitorWithinQuota(ctx context.Context, user store.User, params func() (store.CreateMonitorParams, error)) (store.Monitor, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return store.Monitor{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int4, $2::int4)`, monitorQuotaLock, user.ID); err != nil {
		return store.Monitor{}, false, err
	}
	queries := s.queries.WithTx(tx)
	count, err := queries.CountMonitorsByUser(ctx, user.ID)
	if err != nil {
		return store.Monitor{}, false, err
	}
	if count >= int64(s.maxMonitors(user)) {
		return store.Monitor{}, true, nil
	}
	arg, err := params()
	if err != nil {
		return store.Monitor{}, false, err
	}
	monitor, err := queries.CreateMonitor(ctx, arg)
	if err != nil {
		return store.Monitor{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return store.Monitor{}, false, err
	}
	return monitor, false, nil
}

// GET /api/v1/monitors
func (s *Server) handleListMonitors(w http.ResponseWriter, r *http.Request) {
	monitors, err := s.queries.ListMonitorsByUser(r.Context(), currentUser(r).ID)
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	out := make([]monitorJSON, 0, len(monitors))
	for _, m := range monitors {
		out = append(out, monitorResponse(m))
	}
	writeJSON(w, http.StatusOK, out)
}

// monitorID narrows a parsed path id to INT4; ids outside the range match no monitor.
func monitorIDValue(id int64) (int32, bool) {
	if id > math.MaxInt32 || id < math.MinInt32 {
		return 0, false
	}
	return int32(id), true
}

// ownMonitor loads the user's monitor; ok is false when it is missing or not theirs.
func (s *Server) ownMonitor(ctx context.Context, id int64, user store.User) (store.Monitor, bool, error) {
	monitorID, ok := monitorIDValue(id)
	if !ok {
		return store.Monitor{}, false, nil
	}
	m, err := s.queries.GetMonitorForUser(ctx, store.GetMonitorForUserParams{ID: monitorID, UserID: user.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Monitor{}, false, nil
	}
	return m, err == nil, err
}

// PATCH /api/v1/monitors/{id}
func (s *Server) handleUpdateMonitor(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	body := bodyFrom(r)
	if v := validateMonitorBody(body, false); v.failed() {
		writeValidationErrors(w, v.messages)
		return
	}
	user := currentUser(r)
	monitor, found, err := s.ownMonitor(r.Context(), id, user)
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, monitorNotFoundForUpdate)
		return
	}

	checkType := sentString(body, "check_type")
	if checkType != nil && !validCheckTypes[*checkType] {
		writeError(w, http.StatusBadRequest, "Unknown checker type: "+*checkType)
		return
	}
	var frequency *int32
	if _, ok := sent(body, "frequency"); ok {
		value := frequencyValue(body)
		if minimum := s.minFrequency(user); value < float64(minimum) {
			frequencyTooLow(w, minimum)
			return
		}
		n, err := toInt32(value)
		if err != nil {
			writeInternalError(w, r, err)
			return
		}
		frequency = &n
	}
	var config []byte
	if value, ok := sent(body, "check_config"); ok {
		if config, err = checkConfigJSON(value); err != nil {
			writeInternalError(w, r, err)
			return
		}
	}

	updated, err := s.queries.UpdateMonitor(r.Context(), store.UpdateMonitorParams{
		Name: sentString(body, "name"), Target: sentString(body, "target"), CheckType: checkType,
		CheckConfig: config, Frequency: frequency, ID: monitor.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) { // deleted concurrently
		writeError(w, http.StatusNotFound, monitorNotFoundForUpdate)
		return
	}
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, monitorResponse(updated))
}

// DELETE /api/v1/monitors/{id}; check results and alerts cascade (ON DELETE CASCADE).
func (s *Server) handleDeleteMonitor(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	monitor, found, err := s.ownMonitor(r.Context(), id, currentUser(r))
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, monitorNotFoundForDelete)
		return
	}
	if err := s.queries.DeleteMonitor(r.Context(), monitor.ID); err != nil {
		writeInternalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "Monitor deleted successfully"})
}

// readableMonitor parses {id} and ?limit and checks the monitor exists (404) and belongs
// to the user (403). A negative limit is rejected like a non-numeric one (PostgreSQL
// refuses a negative LIMIT); limits above INT4 are clamped.
func (s *Server) readableMonitor(w http.ResponseWriter, r *http.Request, defaultLimit int64) (int32, int32, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return 0, 0, false
	}
	limit, ok := queryInt(w, r, "limit", defaultLimit)
	if !ok {
		return 0, 0, false
	}
	if limit < 0 {
		writeError(w, http.StatusBadRequest, numericStringExpected)
		return 0, 0, false
	}
	limit = min(limit, math.MaxInt32)

	monitorID, ok := monitorIDValue(id)
	if !ok {
		writeError(w, http.StatusNotFound, monitorNotFound)
		return 0, 0, false
	}
	monitor, err := s.queries.GetMonitor(r.Context(), monitorID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, monitorNotFound)
		return 0, 0, false
	}
	if err != nil {
		writeInternalError(w, r, err)
		return 0, 0, false
	}
	if monitor.UserID != currentUser(r).ID {
		writeError(w, http.StatusForbidden, monitorHistoryForbidden)
		return 0, 0, false
	}
	return monitor.ID, int32(limit), true
}

// GET /api/v1/monitors/{id}/history?limit=50
func (s *Server) handleMonitorHistory(w http.ResponseWriter, r *http.Request) {
	id, limit, ok := s.readableMonitor(w, r, defaultHistoryLimit)
	if !ok {
		return
	}
	results, err := s.queries.ListCheckResults(r.Context(), store.ListCheckResultsParams{MonitorID: id, Limit: limit})
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	out := make([]checkResultJSON, 0, len(results))
	for _, c := range results {
		out = append(out, checkResultResponse(c))
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v1/monitors/{id}/alerts?limit=20
func (s *Server) handleMonitorAlerts(w http.ResponseWriter, r *http.Request) {
	id, limit, ok := s.readableMonitor(w, r, defaultAlertsLimit)
	if !ok {
		return
	}
	alerts, err := s.queries.ListAlerts(r.Context(), store.ListAlertsParams{MonitorID: id, Limit: limit})
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	out := make([]alertJSON, 0, len(alerts))
	for _, a := range alerts {
		out = append(out, alertResponse(a))
	}
	writeJSON(w, http.StatusOK, out)
}
