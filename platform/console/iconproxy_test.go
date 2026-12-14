package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// GET /api/icons?ref= (entity-icons design D-11, task 19.4): the console's
// own proxy to the manager's /state/icons?ref=, never the manager directly
// and never a third party from the browser.

func iconProxyUnderTest(t *testing.T, handler http.HandlerFunc) *API {
	t.Helper()
	mgrSrv := httptest.NewServer(handler)
	t.Cleanup(mgrSrv.Close)
	mgr := NewManager(mgrSrv.URL, "test-token")
	return &API{mgr: mgr}
}

func TestHandleIconProxyServesTheManagersStoredIconVerbatim(t *testing.T) {
	a := iconProxyUnderTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/state/icons" || r.URL.Query().Get("ref") != "mdi:kubernetes" {
			t.Fatalf("unexpected manager request: %s", r.URL)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Fatalf("Authorization = %q", got)
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<svg>k8s</svg>"))
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/icons?ref=mdi:kubernetes", nil)
	a.handleIconProxy(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if rec.Body.String() != "<svg>k8s</svg>" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestHandleIconProxyRefusesAMissingRef(t *testing.T) {
	a := iconProxyUnderTest(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("the manager must not be reached with no ref")
	})
	rec := httptest.NewRecorder()
	a.handleIconProxy(rec, httptest.NewRequest("GET", "/api/icons", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rec.Code)
	}
}

func TestHandleIconProxyPassesThroughA404(t *testing.T) {
	a := iconProxyUnderTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/icons?ref=mdi:does-not-exist", nil)
	a.handleIconProxy(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
}

// A URL reference's own "//" must reach the manager whole, over the query
// string — the same reason the manager's own route reads ?ref= and not a
// path segment (design.md D-11).
func TestHandleIconProxyCarriesAURLReferenceWithEmbeddedSlashesWhole(t *testing.T) {
	const ref = "https://example.com/logos/widget.svg"
	a := iconProxyUnderTest(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("ref"); got != ref {
			t.Fatalf("ref = %q, want %q", got, ref)
		}
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/icons?ref="+url.QueryEscape(ref), nil)
	a.handleIconProxy(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}
