package httpmux

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"

	"sigs.k8s.io/controller-runtime/pkg/log"
)

// Leader is what the proxy asks of the process: whether this replica holds
// the leader-election Lease, and where the holder listens ("host:port", empty
// when unknown).
type Leader struct {
	IsLeader func(context.Context) bool
	Target   func(context.Context) string
}

// LeaderProxy makes every route a dumb proxy on a non-leader
// (hardcode-manager-replicas), except the paths exempt reports on, which
// answer from this replica. exempt is called before IsLeader, so a path it
// names never asks the Lease.
//
// A handler reached despite this (the proxy attempt failed, or none applied)
// falls through to its OWN local behaviour unchanged: ordinary, replica-safe
// handling that needed no leader at all.
func LeaderProxy(l Leader, exempt func(path string) bool) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if exempt(r.URL.Path) || l.IsLeader(r.Context()) {
				next.ServeHTTP(w, r)
				return
			}
			// The proxy reads the body to forward it, and a failed attempt leaves
			// nothing to read. A request that falls through to the local handler
			// must still carry its body, or a POST reaches its handler empty and
			// is refused as the caller's mistake while the real cause was a leader
			// mid-rollout. Bodies on this surface are small JSON, so hold a copy.
			held, restore := holdBody(r)
			if proxyToLeader(l, w, r) {
				return
			}
			restore(held)
			next.ServeHTTP(w, r)
		})
	}
}

// maxHeldBody bounds the copy kept for a fall-through. A body past it cannot
// be replayed, and is forwarded as it comes.
const maxHeldBody = 1 << 20

// noRestore is the restore function for a body that was not held.
func noRestore([]byte) {
	// Nothing was held, so there is nothing to put back.
}

// holdBody reads r's body into memory so it can be forwarded and, if the
// forward fails, handed to the local handler. It returns the bytes and a
// function that restores them onto r. A request with no body, or one too large
// to hold, is left alone.
func holdBody(r *http.Request) ([]byte, func([]byte)) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, noRestore
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxHeldBody+1))
	if err != nil || len(data) > maxHeldBody {
		// Put back what was read ahead of the rest, so the stream is whole.
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(data), r.Body), r.Body}
		return nil, noRestore
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return data, func(b []byte) { r.Body = io.NopCloser(bytes.NewReader(b)) }
}

// proxyToLeader reverse-proxies the request to whichever pod the Lease says
// is leader, reporting whether it managed to. A failed proxy (leader
// unknown, dial refused, a handoff mid-flight) is reported false so the
// caller falls back to the ordinary 503-and-retry — never serves a half
// answer from this replica's own state.
func proxyToLeader(l Leader, w http.ResponseWriter, r *http.Request) bool {
	target := l.Target(r.Context())
	if target == "" {
		return false
	}
	u := &url.URL{Scheme: "http", Host: target}
	proxied := false
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			pr.Out.Host = u.Host
		},
		ErrorHandler: func(_ http.ResponseWriter, req *http.Request, err error) {
			log.FromContext(req.Context()).Info("leader proxy failed, falling back", "target", target, "error", err.Error())
			// No response written: the caller falls back to 503-and-retry on a false
			// return, so nothing more needs writing here. Writing a second
			// response on top of one ReverseProxy may have started would
			// panic on a non-empty body already flushed.
		},
		ModifyResponse: func(resp *http.Response) error {
			proxied = true
			return nil
		},
	}
	proxy.ServeHTTP(w, r)
	return proxied
}
