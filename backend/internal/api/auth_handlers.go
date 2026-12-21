package api

import "net/http"

// Auth handlers (task T3). Routing, throttling ("auth": login 5/60 s, demo-login 30/60 s)
// and body decoding are wired in routes.go; read the body with bodyFrom(r).

// POST /api/v1/auth/login
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}

// POST /api/v1/auth/demo-login
func (s *Server) handleDemoLogin(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}
