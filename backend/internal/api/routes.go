package api

import (
	"net/http"
	"strings"
	"time"
)

const prefix = "/api/v1"

// route is one entry of the HTTP contract. public routes skip JWT authentication;
// throttles are the named throttlers on top of "default".
type route struct {
	method    string
	path      string
	public    bool
	throttles []throttleRule
	handler   http.HandlerFunc
}

var (
	authLogin     = throttleRule{name: "auth", limit: 5, window: time.Minute}
	authRegister  = throttleRule{name: "auth", limit: 5, window: time.Minute}
	authDemoLogin = throttleRule{name: "auth", limit: 30, window: time.Minute}
	monitorWrites = throttleRule{name: "monitors", limit: 20, window: time.Minute}
)

// routeTable lists all 13 routes of the contract.
func (s *Server) routeTable() []route {
	return []route{
		{method: "GET", path: "/", public: true, handler: s.handleRoot},
		{method: "GET", path: prefix + "/health", public: true, handler: s.handleHealth},
		{method: "GET", path: prefix + "/public/status", public: true, handler: s.handlePublicStatus},

		{method: "POST", path: prefix + "/auth/login", public: true, throttles: []throttleRule{authLogin}, handler: s.handleLogin},
		{method: "POST", path: prefix + "/auth/demo-login", public: true, throttles: []throttleRule{authDemoLogin}, handler: s.handleDemoLogin},

		{method: "POST", path: prefix + "/users", public: true, throttles: []throttleRule{authRegister}, handler: s.handleCreateUser},
		{method: "GET", path: prefix + "/users/me", handler: s.handleMe},

		{method: "POST", path: prefix + "/monitors", throttles: []throttleRule{monitorWrites}, handler: s.handleCreateMonitor},
		{method: "GET", path: prefix + "/monitors", handler: s.handleListMonitors},
		{method: "PATCH", path: prefix + "/monitors/{id}", throttles: []throttleRule{monitorWrites}, handler: s.handleUpdateMonitor},
		{method: "DELETE", path: prefix + "/monitors/{id}", handler: s.handleDeleteMonitor},
		{method: "GET", path: prefix + "/monitors/{id}/history", handler: s.handleMonitorHistory},
		{method: "GET", path: prefix + "/monitors/{id}/alerts", handler: s.handleMonitorAlerts},
	}
}

// routes builds the router. Each route also answers with a trailing slash (same handler,
// same rate-limit windows); anything else is Nest's 404 "Cannot METHOD path". Per route
// the chain is default throttler → named throttler → JWT (protected routes) → handler.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.routeTable() {
		var h http.Handler = rt.handler
		if !rt.public {
			h = s.authenticate(h)
		}
		key := rt.method + " " + rt.path
		defaultRule := throttleRule{name: "default", limit: s.cfg.ThrottleDefaultLimit, window: s.cfg.ThrottleDefaultTTL}
		h = s.throttle(key, append([]throttleRule{defaultRule}, rt.throttles...), h)

		if rt.path == "/" {
			mux.Handle(rt.method+" /{$}", h)
			continue
		}
		mux.Handle(key, h)
		mux.Handle(rt.method+" "+strings.TrimSuffix(rt.path, "/")+"/{$}", h)
	}
	mux.HandleFunc("/", writeNotFound)
	return mux
}
