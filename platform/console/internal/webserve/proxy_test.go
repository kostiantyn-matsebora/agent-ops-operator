package webserve

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestProxyPassesHeadersUntouchedAndInventsNone(t *testing.T) {
	var got http.Header
	var gotPath string
	be := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got, gotPath = r.Header.Clone(), r.URL.Path
	}))
	defer be.Close()
	px := httptest.NewServer(NewAPIProxy(mustURL(t, be.URL)))
	defer px.Close()

	req := newGet(t, px.URL+"/api/x")
	req.Header.Set("X-Auth-Request-User", "alice")
	req.Header.Set("X-Forwarded-Email", "a@example.com")
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("Authorization", "Bearer t")
	req.Header.Set("Keep-Alive", "timeout=5")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if gotPath != "/api/x" {
		t.Fatalf("path %q", gotPath)
	}
	for k, v := range map[string]string{"X-Auth-Request-User": "alice", "X-Forwarded-Email": "a@example.com",
		"Authorization": "Bearer t", "X-Forwarded-For": "203.0.113.9"} {
		if got.Get(k) != v {
			t.Fatalf("%s: got %q want %q", k, got.Get(k), v)
		}
	}
	if got.Get("Keep-Alive") != "" {
		t.Fatal("a hop-by-hop header must not pass")
	}
}

func TestProxyAddsNoForwardedFor(t *testing.T) {
	var got http.Header
	be := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	defer be.Close()
	px := httptest.NewServer(NewAPIProxy(mustURL(t, be.URL)))
	defer px.Close()
	resp, err := http.DefaultClient.Do(newGet(t, px.URL+"/api/x"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for _, k := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Forwarded", "X-Auth-Request-User"} {
		if v := got.Values(k); len(v) != 0 {
			t.Fatalf("%s invented: %v", k, v)
		}
	}
}

func TestProxyDropsHeadersNamedByConnection(t *testing.T) {
	h := http.Header{"Connection": {"X-Drop, close"}, "X-Drop": {"1"}, "X-Keep": {"1"}}
	stripHopByHop(h)
	if h.Get("X-Drop") != "" || h.Get("Connection") != "" || h.Get("X-Keep") != "1" {
		t.Fatalf("got %v", h)
	}
}

func TestProxyStreamsAnEventWithoutDelay(t *testing.T) {
	release := make(chan struct{})
	be := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: one\n\n"))
		w.(http.Flusher).Flush()
		<-release // the stream stays open: only a flushing proxy delivers the event
	}))
	defer be.Close()
	defer close(release)
	px := httptest.NewServer(NewAPIProxy(mustURL(t, be.URL)))
	defer px.Close()

	resp, err := http.DefaultClient.Do(newGet(t, px.URL+"/api/stream")) //nolint:bodyclose // closed by the defer below
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(resp.Body).ReadString('\n')
		line <- l
	}()
	select {
	case l := <-line:
		if strings.TrimSpace(l) != "data: one" {
			t.Fatalf("got %q", l)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("event was buffered by the proxy")
	}
}

func TestFrontendRoutesAPIAndEntryPage(t *testing.T) {
	be := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("backend:" + r.URL.Path))
	}))
	defer be.Close()
	ui := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ui")) })
	h, err := NewFrontend(mustURL(t, be.URL), ui)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"/api/a": "backend:/api/a", "/api": "backend:/api", "/conversations/x": "ui", "/apix": "ui"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, http.NoBody))
		if rec.Body.String() != want {
			t.Fatalf("%s: got %q want %q", path, rec.Body.String(), want)
		}
	}
}

func TestNewFrontendRefusesARelativeBackend(t *testing.T) {
	if _, err := NewFrontend(mustURL(t, "backend:8080"), http.NotFoundHandler()); err == nil {
		t.Fatal("a backend URL without scheme and host must be refused")
	}
	if _, err := NewFrontend(nil, http.NotFoundHandler()); err == nil {
		t.Fatal("nil backend must be refused")
	}
}

func newGet(t *testing.T, target string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	return req
}
