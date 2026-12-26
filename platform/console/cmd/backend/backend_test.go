package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
)

type emptySource struct{}

func (emptySource) List(context.Context, string) ([]*core.Object, string, error) {
	return nil, "1", nil
}
func (emptySource) Get(context.Context, string, string) (*core.Object, error) {
	return nil, errors.New("no such object")
}
func (emptySource) Watch(ctx context.Context, _, _ string, _ func(string, *core.Object)) error {
	<-ctx.Done()
	return fmt.Errorf("watch ended: %w", ctx.Err())
}

func fakeManager(t *testing.T, channels string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/channel/channels" {
			_, _ = w.Write([]byte(channels))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func serve(t *testing.T, channels string) http.Handler {
	t.Helper()
	mgr := fakeManager(t, channels)
	cfg := &core.Config{ManagerURL: mgr.URL, AdapterToken: "t", AdapterName: "console", UIToken: "secret", AuthEnabled: true, WriteEnabled: true}
	return newBackend(context.Background(), cfg, emptySource{}).server.Handler()
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	return serveRequest(h, path, "")
}

func getAuthed(h http.Handler, path string) *httptest.ResponseRecorder {
	return serveRequest(h, path, "Bearer secret")
}

func serveRequest(h http.Handler, path, authorization string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, http.NoBody)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestBackendServesHealthzWithNoModuleAndNoCredential(t *testing.T) {
	if rec := get(serve(t, `[]`), "/healthz"); rec.Code != http.StatusOK {
		t.Fatalf("/healthz = %d", rec.Code)
	}
}

func TestBackendNamesAModuleTheChannelConfigDisables(t *testing.T) {
	h := serve(t, `[{"name":"console","config":{"modules":{"topology":{"enabled":false}}}}]`)
	rec := getAuthed(h, "/api/topology/graph")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "module_disabled") {
		t.Fatalf("a disabled module = %d %q", rec.Code, rec.Body.String())
	}
	// an enabled module that is not composed yet is not claimed to be disabled
	if rec := getAuthed(h, "/api/queues/x"); strings.Contains(rec.Body.String(), "module_disabled") {
		t.Fatalf("an enabled module was reported disabled: %q", rec.Body.String())
	}
}

func TestBackendStartsOnTheDefaultsWhenTheManagerIsUnreachable(t *testing.T) {
	cfg := &core.Config{ManagerURL: "http://127.0.0.1:1", AdapterToken: "t", AdapterName: "console", UIToken: "secret", AuthEnabled: true}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the wait for the Channel's config is bounded by the caller's context
	h := newBackend(ctx, cfg, emptySource{}).server.Handler()
	if rec := get(h, "/healthz"); rec.Code != http.StatusOK {
		t.Fatalf("/healthz = %d", rec.Code)
	}
}
