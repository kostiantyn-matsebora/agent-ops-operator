package core

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// GET /api/icons?ref= is the console's own proxy to the manager's
// /state/icons?ref=, never the manager directly and never a third party from the
// browser.

func iconProxy(t *testing.T, handler http.HandlerFunc) http.Handler {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return IconProxy(NewManager(srv.URL, "test-token"))
}

func getIcon(h http.Handler, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, http.NoBody)) //nolint:noctx // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	return rec
}

func TestIconProxyServesTheManagersStoredIconVerbatim(t *testing.T) {
	h := iconProxy(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/state/icons" || r.URL.Query().Get("ref") != "mdi:kubernetes" {
			t.Errorf("unexpected manager request: %s", r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte("<svg>k8s</svg>"))
	})
	rec := getIcon(h, "/api/icons?ref=mdi:kubernetes")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/svg+xml" || rec.Body.String() != "<svg>k8s</svg>" {
		t.Fatalf("%d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

func TestIconProxyRefusesAMissingRefWithoutReachingTheManager(t *testing.T) {
	h := iconProxy(t, func(http.ResponseWriter, *http.Request) { t.Error("the manager must not be reached with no ref") })
	if rec := getIcon(h, "/api/icons"); rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rec.Code)
	}
}

func TestIconProxyPassesThroughAMissingIcon(t *testing.T) {
	h := iconProxy(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	if rec := getIcon(h, "/api/icons?ref=mdi:does-not-exist"); rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
}

func TestIconProxyReportsAnUnreachableManagerAsABadGateway(t *testing.T) {
	h := IconProxy(NewManager("http://127.0.0.1:1", "t"))
	if rec := getIcon(h, "/api/icons?ref=x"); rec.Code != http.StatusBadGateway {
		t.Fatalf("code = %d, want 502", rec.Code)
	}
}

// A URL reference's own "//" must reach the manager whole, over the query string.
func TestIconProxyCarriesAURLReferenceWithEmbeddedSlashesWhole(t *testing.T) {
	const ref = "https://example.com/logos/widget.svg"
	h := iconProxy(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("ref"); got != ref {
			t.Errorf("ref = %q, want %q", got, ref)
		}
	})
	if rec := getIcon(h, "/api/icons?ref="+url.QueryEscape(ref)); rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
}

func TestIconsRouteIsBehindTheGateOnTheCoreHandler(t *testing.T) {
	s := newTestServer(t)
	s.Icons = iconProxy(t, func(http.ResponseWriter, *http.Request) {})
	if rec := do(s.Handler(), "GET", "/api/icons?ref=x", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("an unauthenticated icon read = %d, want 401", rec.Code)
	}
	if rec := do(s.Handler(), "GET", "/api/icons?ref=x", bearer); rec.Code != http.StatusOK {
		t.Fatalf("an authenticated icon read = %d, want 200", rec.Code)
	}
}
