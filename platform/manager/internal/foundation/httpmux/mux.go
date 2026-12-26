package httpmux

import "net/http"

// Middleware wraps a handler, as the leader proxy does.
type Middleware func(http.Handler) http.Handler

// Handler builds the HTTP mux (shared by Start and tests): a fresh mux, the
// caller's registrations, then the middleware around the whole of it, so a
// middleware sees every route and the mux's own 404.
func Handler(register func(*http.ServeMux), wrap Middleware) http.Handler {
	mux := http.NewServeMux()
	register(mux)
	return wrap(mux)
}
