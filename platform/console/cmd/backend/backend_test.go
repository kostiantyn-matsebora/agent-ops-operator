package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/channel/trigger"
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
	b, err := newBackend(context.Background(), cfg, emptySource{})
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	return b.svc.Handler()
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
	// an enabled module is composed, never reported disabled
	if rec := getAuthed(h, "/api/queues/x"); strings.Contains(rec.Body.String(), "module_disabled") {
		t.Fatalf("an enabled module was reported disabled: %q", rec.Body.String())
	}
}

func TestBackendStartsOnTheDefaultsWhenTheManagerIsUnreachable(t *testing.T) {
	cfg := &core.Config{ManagerURL: "http://127.0.0.1:1", AdapterToken: "t", AdapterName: "console", UIToken: "secret", AuthEnabled: true}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the wait for the Channel's config is bounded by the caller's context
	b, err := newBackend(ctx, cfg, emptySource{})
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	h := b.svc.Handler()
	if rec := get(h, "/healthz"); rec.Code != http.StatusOK {
		t.Fatalf("/healthz = %d", rec.Code)
	}
}

func modulesListed(t *testing.T, h http.Handler) []string {
	t.Helper()
	rec := getAuthed(h, "/api/modules")
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/modules = %d %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Modules []struct {
			ID string `json:"id"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(list.Modules))
	for _, m := range list.Modules {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestBackendComposesEveryModuleByDefaultAndWiresTheChannelAdapterToTheConversationsModule(t *testing.T) {
	mgr := fakeManager(t, `[]`)
	cfg := &core.Config{ManagerURL: mgr.URL, AdapterToken: "t", AdapterName: "console", UIToken: "secret", AuthEnabled: true}
	b, err := newBackend(context.Background(), cfg, emptySource{})
	if err != nil {
		t.Fatal(err)
	}
	got := modulesListed(t, b.svc.Handler())
	want := []string{"config", "conversations", "overview", "queues", "topology"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("modules = %v, want %v", got, want)
	}
	if b.receiver == nil {
		t.Fatal("the conversations module's op receiver is what the channel adapter starts with")
	}
}

// A module the install turns off is absent from the list and its prefix answers
// by name; a module that read its contract degrades instead of panicking.
func TestBackendRefusesAnAbsentModuleAndTheModulesThatReadItDegrade(t *testing.T) {
	h := serve(t, `[{"name":"console","config":{"modules":{"conversations":{"enabled":false},"config":{"enabled":false}}}}]`)
	if got := modulesListed(t, h); strings.Join(got, ",") != "overview,queues,topology" {
		t.Fatalf("a disabled module is not listed: %v", got)
	}
	rec := getAuthed(h, "/api/conversations/")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "module_disabled") ||
		!strings.Contains(rec.Body.String(), `"module":"conversations"`) {
		t.Fatalf("an absent module is refused by name: %d %q", rec.Code, rec.Body.String())
	}
	if rec := getAuthed(h, "/api/topology/graph"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unavailable":["conversations"]`) {
		t.Fatalf("the topology names the module it could not read: %d %q", rec.Code, rec.Body.String())
	}
	if rec := getAuthed(h, "/api/overview/summary"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"unavailable":["config"]`) {
		t.Fatalf("the overview names the module it could not read: %d %q", rec.Code, rec.Body.String())
	}
}

// With no conversations module the channel adapter still runs: it acknowledges
// each op (the manager keeps nothing to redeliver) and reports the Channel
// Ready, even though there is no transcript to render. An op refused by the
// absent receiver is logged and still acknowledged, so nothing strands.
func TestBackendServesTheChannelWithNoConversationsModule(t *testing.T) {
	trigger.StreamBackoffInitial, trigger.StreamBackoffMax = 5*time.Millisecond, 10*time.Millisecond
	trigger.ChannelRefreshInterval, trigger.ChannelBootstrapInterval = time.Hour, time.Hour

	var mu sync.Mutex
	acked := map[string]int{}
	mgr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/channel/channels":
			_, _ = w.Write([]byte(`[{"name":"console","config":{"modules":{"conversations":{"enabled":false}}}}]`))
		case r.URL.Path == "/channel/ops/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, "event: op\nid: op-1\ndata: %s\n\n", `{"id":"op-1","channel":"console","kind":"ensure-topic","threadId":"console-u1","conversation":"c1"}`)
		case strings.HasSuffix(r.URL.Path, "/ack"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/channel/ops/"), "/ack")
			mu.Lock()
			acked[id]++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mgr.Close)

	cfg := &core.Config{ManagerURL: mgr.URL, AdapterToken: "t", AdapterName: "console", UIToken: "secret", AuthEnabled: true}
	b, err := newBackend(context.Background(), cfg, emptySource{})
	if err != nil {
		t.Fatal(err)
	}
	if b.receiver != nil {
		t.Fatal("with no conversations module there is no receiver, and the adapter uses the absent one")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.start(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := acked["op-1"]
		mu.Unlock()
		if n > 0 {
			return // acknowledged with no conversations module: the channel is served
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the channel adapter did not acknowledge the op with no conversations module composed")
}
