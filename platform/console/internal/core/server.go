package core

import (
	"net/http"
	"time"
)

// Server is the BFF core assembled: the gate, the registry, the live stream and
// the settings, over the shared sources every component reads through.
type Server struct {
	Settings *Settings
	Gate     *Gate
	Registry *Registry
	Stream   *Stream
	// Icons answers GET /api/icons; nil leaves the route unserved.
	Icons http.Handler
}

// NewServer builds the core. cursor is the activity feed's position, sent on
// the stream's first event.
func NewServer(cfg *Config, cursor func() string) *Server {
	settings := NewSettings(cfg)
	gate := NewGate(settings)
	return &Server{Settings: settings, Gate: gate, Registry: NewRegistry(gate), Stream: NewStream(cursor)}
}

// Handler wires the core's own routes — /healthz, login, logout, session, the
// live stream and the module list — and every registered module's routes.
//
// It holds no page fallback: the browser bundle is the frontend server's.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /api/login", s.Gate.Login)
	mux.HandleFunc("POST /api/logout", s.Gate.Logout)
	mux.HandleFunc("GET /api/session", s.Gate.Session)
	mux.Handle("GET /api/stream", s.Gate.Read(s.Stream))
	if s.Icons != nil {
		mux.Handle("GET /api/icons", s.Gate.Read(s.Icons))
	}
	s.Registry.Mount(mux)
	return mux
}

// HTTPServer returns an http.Server for handler on addr with the header
// timeout every adapter uses.
func HTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
}
