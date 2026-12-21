// Package api is the Sentinel REST API on the standard library net/http router. It keeps
// the HTTP contract of the former NestJS API: routes, JSON shapes, Nest-style errors,
// validation messages, CORS, rate limits and JWT authentication.
//
// routes.go registers every route; handlers live in *_handlers.go files as Server methods.
// Shared helpers: respond.go (JSON, errors, Timestamp), body.go (bodyFrom), validate.go
// (validate/required/optional), middleware.go (pathID, queryInt, currentUser).
package api

import (
	"context"
	"net/http"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/api/config"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Server holds the API dependencies. The function fields default to the database and
// the system clock; unit tests replace them.
type Server struct {
	cfg     config.Config
	pool    *pgxpool.Pool
	queries *store.Queries
	limiter *rateLimiter
	status  *statusCache
	handler http.Handler

	now        func() time.Time
	ping       func(ctx context.Context) error
	lookupUser func(ctx context.Context, email string) (store.User, error)
}

// NewServer returns the API handler backed by pool.
func NewServer(cfg config.Config, pool *pgxpool.Pool) http.Handler {
	return newServer(cfg, pool).Handler()
}

func newServer(cfg config.Config, pool *pgxpool.Pool) *Server {
	s := &Server{
		cfg:     cfg,
		pool:    pool,
		queries: store.New(pool),
		limiter: newRateLimiter(time.Now),
		now:     time.Now,
	}
	s.ping = func(ctx context.Context) error { return s.pool.Ping(ctx) }
	s.lookupUser = func(ctx context.Context, email string) (store.User, error) {
		return s.queries.GetUserByEmail(ctx, email)
	}
	s.status = &statusCache{ttl: cfg.StatusCacheTTL, now: time.Now, load: s.loadPublicStatus}
	s.handler = corsMiddleware(cfg.CORSOrigins, withBody(s.routes()))
	return s
}

// Handler is the complete HTTP handler: CORS, body parsing, routing.
func (s *Server) Handler() http.Handler { return s.handler }
