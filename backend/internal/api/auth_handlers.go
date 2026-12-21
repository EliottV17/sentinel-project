package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/EliottV17/sentinel-project/backend/internal/auth"
	"github.com/EliottV17/sentinel-project/backend/internal/store"
	"github.com/jackc/pgx/v5"
)

// Auth handlers (task T3). Routing, throttling ("auth": login 5/60 s, demo-login 30/60 s)
// and body decoding are wired in routes.go; read the body with bodyFrom(r).

// tokenResponse is the body of both login endpoints.
type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
}

// POST /api/v1/auth/login
//
// The body (JSON or an OAuth2-style form) holds username and password; username is
// tried as an email first, then as a username. Any unknown login or wrong password
// (including a malformed stored hash) is 401; is_active is not checked here.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	body := bodyFrom(r)
	v := validate(body, "username", "password")
	v.required("username", isString(), notEmpty())
	v.required("password", isString(), notEmpty())
	if v.failed() {
		writeValidationErrors(w, v.messages)
		return
	}
	login, _ := stringValue(body, "username")
	password, _ := stringValue(body, "password")

	user, found, err := s.findLoginUser(r.Context(), login)
	if err != nil {
		writeRequestError(w, r, err)
		return
	}
	matched := false
	if found {
		if matched, err = auth.VerifyPasswordContext(r.Context(), user.Password, password); err != nil {
			writeRequestError(w, r, err)
			return
		}
	}
	if !matched {
		writeError(w, http.StatusUnauthorized, "Incorrect username or password")
		return
	}
	ttl := s.cfg.AccessTokenTTL
	if user.IsDemo {
		ttl = s.cfg.DemoAccessTokenTTL
	}
	s.writeToken(w, r, user.Email, user.IsDemo, ttl)
}

// writeRequestError answers a failure of work done for r. When the client went away
// (r's context was cancelled) and err comes from that, the request was abandoned, not
// failed: 503 "Request cancelled", not logged. A passed deadline is a server-side
// timeout (slow database, saturated hashing) and, like anything else, the logged 500.
func writeRequestError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(r.Context().Err(), context.Canceled) && errors.Is(err, context.Canceled) {
		writeError(w, http.StatusServiceUnavailable, "Request cancelled")
		return
	}
	writeInternalError(w, r, err)
}

// findLoginUser looks the identifier up as an email, then as a username.
func (s *Server) findLoginUser(ctx context.Context, login string) (store.User, bool, error) {
	user, err := s.queries.GetUserByEmail(ctx, login)
	if errors.Is(err, pgx.ErrNoRows) {
		user, err = s.queries.GetUserByUsername(ctx, login)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return store.User{}, false, nil
	}
	if err != nil {
		return store.User{}, false, err
	}
	return user, true, nil
}

// POST /api/v1/auth/demo-login
//
// The body is ignored: the token is always for the configured DEMO_USER_EMAIL account,
// which must exist, be active and be a demo account.
func (s *Server) handleDemoLogin(w http.ResponseWriter, r *http.Request) {
	email := s.cfg.DemoUserEmail
	if email == "" {
		writeError(w, http.StatusServiceUnavailable, "Demo account is not configured")
		return
	}
	user, err := s.queries.GetUserByEmail(r.Context(), email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeInternalError(w, r, err)
		return
	}
	if err != nil || !user.IsActive || !user.IsDemo {
		writeError(w, http.StatusServiceUnavailable, "Configured demo account is unavailable")
		return
	}
	s.writeToken(w, r, user.Email, true, s.cfg.DemoAccessTokenTTL)
}

func (s *Server) writeToken(w http.ResponseWriter, r *http.Request, subject string, isDemo bool, ttl time.Duration) {
	token, err := auth.Sign(s.cfg.SecretKey, subject, isDemo, ttl, s.now())
	if err != nil {
		writeInternalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokenResponse{AccessToken: token, TokenType: "bearer"})
}
