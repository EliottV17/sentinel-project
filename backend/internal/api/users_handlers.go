package api

import "net/http"

// User handlers (task T3). POST /users is public and throttled ("auth" 5/60 s);
// GET /users/me runs behind authenticate, so currentUser(r) is the caller.

// POST /api/v1/users
func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}

// GET /api/v1/users/me
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}
