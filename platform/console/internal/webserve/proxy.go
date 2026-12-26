package webserve

import (
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// APIPrefix is the path the frontend hands to the console backend.
const APIPrefix = "/api"

// hopByHop is the set RFC 9110 §7.6.1 defines as meaningful for one connection
// only. Nothing else is removed from a request.
func hopByHop() []string {
	return []string{
		"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
		"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
	}
}

// NewAPIProxy returns the handler that forwards a request to the console
// backend at target.
//
// TRANSPARENT ON PURPOSE. The auth proxy at the ingress sets the identity
// headers and the backend trusts them because its policy admits this server
// alone. So every request header goes through untouched except the hop-by-hop
// set; no X-Forwarded-For is added, and no identity header is read, set or
// rewritten here. The response streams unbuffered (FlushInterval -1), so a
// server-sent event reaches the browser the moment the backend writes it.
func NewAPIProxy(target *url.URL) http.Handler {
	return &httputil.ReverseProxy{
		// Rewrite, not Director: Director's proxy appends X-Forwarded-For.
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			// The proxy strips Forwarded/X-Forwarded-* from Out before Rewrite
			// runs, and the contract is that the client's headers pass as sent.
			pr.Out.Header = pr.In.Header.Clone()
			pr.Out.Host = pr.In.Host
			stripHopByHop(pr.Out.Header)
		},
		FlushInterval: -1,
	}
}

// stripHopByHop removes the standard set and every header the request's own
// Connection header names.
func stripHopByHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopByHop() {
		h.Del(name)
	}
}

// NewFrontend routes /api to the console backend and everything else to the
// SPA handler.
func NewFrontend(backend *url.URL, ui http.Handler) (http.Handler, error) {
	if backend == nil || backend.Scheme == "" || backend.Host == "" {
		return nil, fmt.Errorf("console backend URL %q must be absolute", backend)
	}
	api := NewAPIProxy(backend)
	mux := http.NewServeMux()
	mux.Handle(APIPrefix+"/", api)
	mux.Handle(APIPrefix, api)
	mux.Handle("/", ui)
	return mux, nil
}

// HTTPServer returns an http.Server for handler on addr with the header
// timeout every adapter uses. The frontend wires its own server: importing
// the BFF core for three lines would couple the credential-free container to
// the one that holds every identity.
func HTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
}
