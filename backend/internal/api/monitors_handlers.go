package api

import "net/http"

// Monitor handlers (task T4). Every route runs behind authenticate (currentUser(r));
// POST and PATCH are throttled ("monitors" 20/60 s). Use pathID and queryInt for the
// {id} path value and the limit query parameter.

// POST /api/v1/monitors
func (s *Server) handleCreateMonitor(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}

// GET /api/v1/monitors
func (s *Server) handleListMonitors(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}

// PATCH /api/v1/monitors/{id}
func (s *Server) handleUpdateMonitor(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}

// DELETE /api/v1/monitors/{id}
func (s *Server) handleDeleteMonitor(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}

// GET /api/v1/monitors/{id}/history?limit=50
func (s *Server) handleMonitorHistory(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}

// GET /api/v1/monitors/{id}/alerts?limit=20
func (s *Server) handleMonitorAlerts(w http.ResponseWriter, r *http.Request) {
	writeNotImplemented(w)
}
