package api

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5"
)

// ---- Path and query integers (Nest ParseIntPipe) ----

const numericStringExpected = "Validation failed (numeric string is expected)"

var numericString = regexp.MustCompile(`^-?\d+$`)

func parseIntParam(raw string) (int64, error) {
	if !numericString.MatchString(raw) {
		return 0, errors.New(numericStringExpected)
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, errors.New(numericStringExpected)
	}
	return n, nil
}

// pathID parses the {id} path value; on failure it writes the 400 and returns false.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := parseIntParam(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, numericStringExpected)
		return 0, false
	}
	return id, true
}

// queryInt parses an optional integer query parameter (DefaultValuePipe + ParseIntPipe);
// on failure it writes the 400 and returns false.
func queryInt(w http.ResponseWriter, r *http.Request, name string, fallback int64) (int64, bool) {
	values, present := r.URL.Query()[name]
	if !present {
		return fallback, true
	}
	if len(values) != 1 {
		writeError(w, http.StatusBadRequest, numericStringExpected)
		return 0, false
	}
	n, err := parseIntParam(values[0])
	if err != nil {
		writeError(w, http.StatusBadRequest, numericStringExpected)
		return 0, false
	}
	return n, true
}

// ---- Client IP (Express "trust proxy" 1) ----

// clientIP is the last X-Forwarded-For entry when present, otherwise the remote address.
// Like Express "trust proxy" 1 this trusts exactly one hop: the API must sit behind
// exactly one trusted reverse proxy that appends the client address, or be reached
// directly with no proxy (then clients can spoof the header and their rate-limit key).
func clientIP(r *http.Request) string {
	forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	entries := strings.Split(forwarded, ",")
	for i := len(entries) - 1; i >= 0; i-- {
		if entry := strings.TrimSpace(entries[i]); entry != "" {
			return entry
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---- CORS (Express cors with credentials: true) ----

const corsMethods = "GET,HEAD,PUT,PATCH,POST,DELETE"

// corsMiddleware reflects allowed origins (["*"] allows any) with credentials and
// answers every OPTIONS preflight with 204.
func corsMiddleware(origins []string, next http.Handler) http.Handler {
	anyOrigin := len(origins) == 1 && origins[0] == "*"
	allowed := make(map[string]bool, len(origins))
	for _, origin := range origins {
		allowed[origin] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Add("Vary", "Origin")
		if origin := r.Header.Get("Origin"); origin != "" && (anyOrigin || allowed[origin]) {
			h.Set("Access-Control-Allow-Origin", origin)
		}
		h.Set("Access-Control-Allow-Credentials", "true")
		if r.Method != http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		h.Set("Access-Control-Allow-Methods", corsMethods)
		if requested := r.Header.Get("Access-Control-Request-Headers"); requested != "" {
			h.Add("Vary", "Access-Control-Request-Headers")
			h.Set("Access-Control-Allow-Headers", requested)
		}
		h.Set("Content-Length", "0")
		w.WriteHeader(http.StatusNoContent)
	})
}

// ---- Rate limiting (fixed window per route + throttler + client IP) ----

const (
	rateLimitSweepInterval = time.Minute
	// maxRateWindows bounds the limiter memory (one window per route, throttler and
	// client IP).
	maxRateWindows = 100_000
)

type rateWindow struct {
	count     int
	startedAt time.Time
	resetAt   time.Time
}

// rateLimiter keeps fixed windows in memory; expired windows are swept at most once per
// rateLimitSweepInterval, during a hit. At most maxWindows windows live at once: a new
// window at the cap first sweeps expired windows and, if still full, evicts the oldest
// live ones (an evicted client simply starts a new window).
type rateLimiter struct {
	mu         sync.Mutex
	now        func() time.Time
	windows    map[string]*rateWindow
	nextSweep  time.Time
	maxWindows int
}

func newRateLimiter(now func() time.Time) *rateLimiter {
	return &rateLimiter{
		now: now, windows: map[string]*rateWindow{},
		nextSweep: now().Add(rateLimitSweepInterval), maxWindows: maxRateWindows,
	}
}

// sweep deletes expired windows and schedules the next periodic sweep.
func (l *rateLimiter) sweep(now time.Time) {
	for k, w := range l.windows {
		if !now.Before(w.resetAt) {
			delete(l.windows, k)
		}
	}
	l.nextSweep = now.Add(rateLimitSweepInterval)
}

// makeRoom frees space for one new window when the cap is reached: expired windows go
// first; if every window is live, the oldest tenth (at least one) is evicted so the
// O(n log n) eviction runs at most once per maxWindows/10 new windows.
func (l *rateLimiter) makeRoom(now time.Time) {
	if len(l.windows) < l.maxWindows {
		return
	}
	l.sweep(now)
	if len(l.windows) < l.maxWindows {
		return
	}
	keys := make([]string, 0, len(l.windows))
	for k := range l.windows {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return l.windows[a].startedAt.Compare(l.windows[b].startedAt)
	})
	evict := max(1, l.maxWindows/10, len(l.windows)-l.maxWindows+1)
	for _, k := range keys[:min(evict, len(keys))] {
		delete(l.windows, k)
	}
}

// hit counts a request for key. When the window already holds limit requests it is
// blocked and retryAfter is the whole seconds until the window resets.
func (l *rateLimiter) hit(key string, limit int, window time.Duration) (allowed bool, retryAfter int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if !now.Before(l.nextSweep) {
		l.sweep(now)
	}
	w, ok := l.windows[key]
	if !ok || !now.Before(w.resetAt) {
		if !ok {
			l.makeRoom(now)
		}
		w = &rateWindow{startedAt: now, resetAt: now.Add(window)}
		l.windows[key] = w
	}
	if w.count >= limit {
		return false, max(1, int(math.Ceil(w.resetAt.Sub(now).Seconds())))
	}
	w.count++
	return true, 0
}

func (l *rateLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.windows)
}

// throttleRule is a named throttler limit for one route.
type throttleRule struct {
	name   string
	limit  int
	window time.Duration
}

// throttle applies the rules in order, like @nestjs/throttler: each rule counts the
// request; the first exhausted one answers 429 with Retry-After.
func (s *Server) throttle(route string, rules []throttleRule, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		for _, rule := range rules {
			allowed, retryAfter := s.limiter.hit(route+"|"+rule.name+"|"+ip, rule.limit, rule.window)
			if !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeJSON(w, http.StatusTooManyRequests, nestError{
					StatusCode: http.StatusTooManyRequests, Message: "ThrottlerException: Too Many Requests",
				})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// ---- JWT authentication ----

type userKey struct{}

// currentUser returns the authenticated user; only valid behind authenticate.
func currentUser(r *http.Request) store.User {
	user, _ := userFromContext(r.Context())
	return user
}

func userFromContext(ctx context.Context) (store.User, bool) {
	user, ok := ctx.Value(userKey{}).(store.User)
	return user, ok
}

// bearerToken mirrors passport-jwt's fromAuthHeaderAsBearerToken.
func bearerToken(r *http.Request) (string, bool) {
	fields := strings.Fields(r.Header.Get("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "bearer") {
		return "", false
	}
	return fields[1], true
}

// authenticate requires a valid HS256 bearer token whose sub is an active user's email
// and stores that user (from the database, including is_demo) in the request context.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "Not authenticated")
			return
		}
		claims, err := auth.Verify(s.cfg.SecretKey, token, s.now())
		if err != nil {
			writeError(w, http.StatusUnauthorized, "Not authenticated")
			return
		}
		if claims.Subject == "" {
			writeError(w, http.StatusUnauthorized, "Could not validate credentials")
			return
		}
		user, err := s.lookupUser(r.Context(), claims.Subject)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "Could not validate credentials")
			return
		}
		if err != nil {
			writeInternalError(w, r, err)
			return
		}
		if !user.IsActive {
			writeError(w, http.StatusBadRequest, "Inactive user")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, user)))
	})
}
