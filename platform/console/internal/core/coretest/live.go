package coretest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// waitLimit bounds every wait a fixture makes.
const waitLimit = 3 * time.Second

// LiveSource is a source whose watch a test can drive: it lists the objects it
// was built with and delivers every Emit to the watch of that kind.
type LiveSource struct {
	objs []*kernel.Object

	mu  sync.Mutex
	fns map[string]func(string, *kernel.Object)
}

// NewLiveSource builds a source over objs.
func NewLiveSource(objs ...*kernel.Object) *LiveSource {
	return &LiveSource{objs: objs, fns: map[string]func(string, *kernel.Object){}}
}

// List lists the objects of kind.
func (s *LiveSource) List(ctx context.Context, kind string) ([]*kernel.Object, string, error) {
	return staticSource{objs: s.objs}.List(ctx, kind)
}

// Get returns one object.
func (s *LiveSource) Get(ctx context.Context, kind, name string) (*kernel.Object, error) {
	return staticSource{objs: s.objs}.Get(ctx, kind, name)
}

// Watch registers the kind's delivery function and holds until ctx ends.
func (s *LiveSource) Watch(ctx context.Context, kind, _ string, fn func(string, *kernel.Object)) error {
	s.mu.Lock()
	s.fns[kind] = fn
	s.mu.Unlock()
	<-ctx.Done()
	return errors.New("watch ended")
}

// Emit delivers a watch event (ADDED, MODIFIED, DELETED) for o once its kind is
// being watched.
func (s *LiveSource) Emit(t *testing.T, eventType string, o *kernel.Object) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		fn := s.fns[o.Kind]
		s.mu.Unlock()
		if fn != nil {
			fn(eventType, o)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("coretest: nothing watches %s", o.Kind)
}

// LiveServices is Services over a LiveSource the test can Emit through.
func LiveServices(t *testing.T, cfg *core.Config, objs ...*kernel.Object) (*core.Services, *LiveSource) {
	t.Helper()
	src := NewLiveSource(objs...)
	svc := core.NewServices(cfg, src)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go svc.Cache.Run(ctx)
	if !svc.Cache.WaitForSync(ctx) {
		t.Fatal("coretest: the cache did not sync")
	}
	return svc, src
}

// SSE is an open GET /api/stream connection recorded in memory.
type SSE struct {
	mu     sync.Mutex
	header http.Header
	body   strings.Builder
	cancel context.CancelFunc
	done   chan struct{}
}

// Header returns the response headers.
func (s *SSE) Header() http.Header { return s.header }

// WriteHeader ignores the status: a test reads the body.
func (s *SSE) WriteHeader(int) {}

// Write records the bytes.
func (s *SSE) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.body.Write(b) //nolint:wrapcheck // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
}

// Flush satisfies http.Flusher.
func (s *SSE) Flush() {}

// Body is everything received so far.
func (s *SSE) Body() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.body.String()
}

// WaitFor polls the body until ok reports true.
func (s *SSE) WaitFor(t *testing.T, what string, ok func(body string) bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		if ok(s.Body()) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("coretest: %s not seen on the stream:\n%s", what, s.Body())
}

// Close ends the connection and waits for the handler to return.
func (s *SSE) Close() {
	s.cancel()
	<-s.done
}

// OpenStream opens GET /api/stream on h as an authenticated browser and waits for
// the opening resync.
func OpenStream(t *testing.T, h http.Handler) *SSE {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/stream", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+Token)
	s := &SSE{header: http.Header{}, cancel: cancel, done: make(chan struct{})}
	go func() { h.ServeHTTP(s, req); close(s.done) }()
	t.Cleanup(s.Close)
	s.WaitFor(t, "the opening resync", func(b string) bool { return strings.Contains(b, "event: resync") })
	return s
}

// Events returns the decoded data of every `event: name` frame in body.
func Events(t *testing.T, body, name string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, frame := range strings.Split(body, "\n\n") {
		lines := strings.Split(strings.TrimSpace(frame), "\n")
		if len(lines) < 2 || lines[0] != "event: "+name {
			continue
		}
		var v map[string]any
		if err := jsonUnmarshal(strings.TrimPrefix(lines[1], "data: "), &v); err != nil {
			t.Fatalf("coretest: bad %s event %q: %v", name, lines[1], err)
		}
		out = append(out, v)
	}
	return out
}
