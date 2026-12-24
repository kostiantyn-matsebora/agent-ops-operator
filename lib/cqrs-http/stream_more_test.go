package httptransport_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
)

func TestWriteSSEKeepAliveWritesTheComment(t *testing.T) {
	w := httptest.NewRecorder()
	if err := httptransport.WriteSSEKeepAlive(w); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.Body.String(), ": keep-alive") {
		t.Fatalf("got %q", w.Body.String())
	}
}

func TestWriteSSEFrameOmitsTheIDLineWhenAbsent(t *testing.T) {
	w := httptest.NewRecorder()
	if err := httptransport.WriteSSEFrame(w, httptransport.Frame{Event: "put", Data: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(w.Body.String(), "id:") {
		t.Fatalf("no id means no id line: %q", w.Body.String())
	}
}

// failWriter is an http.ResponseWriter and http.Flusher whose Write always
// fails, so WriteSSEFrame/WriteSSEKeepAlive's write-error branches run and a
// pump loop sees a dead connection.
type failWriter struct {
	header http.Header
}

func newFailWriter() *failWriter { return &failWriter{header: http.Header{}} }

func (f *failWriter) Header() http.Header       { return f.header }
func (f *failWriter) WriteHeader(int)           {}
func (f *failWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }
func (f *failWriter) Flush()                    {}

func TestWriteSSEFrameReportsAWriteFailure(t *testing.T) {
	w := newFailWriter()
	if err := httptransport.WriteSSEFrame(w, httptransport.Frame{Event: "put", ID: "1", Data: []byte(`{}`)}); err == nil {
		t.Fatal("a dead connection must report its write error")
	}
	if err := httptransport.WriteSSEFrame(w, httptransport.Frame{Event: "put", Data: []byte(`{}`)}); err == nil {
		t.Fatal("a dead connection must report its write error even with no id")
	}
}

func TestWriteSSEKeepAliveReportsAWriteFailure(t *testing.T) {
	w := newFailWriter()
	if err := httptransport.WriteSSEKeepAlive(w); err == nil {
		t.Fatal("a dead connection must report its write error")
	}
}

// nonFlushingWriter has no Flush method, exercising PumpSSE's
// "streaming unsupported" refusal.
type nonFlushingWriter struct {
	header http.Header
	buf    bytes.Buffer
	code   int
}

func newNonFlushingWriter() *nonFlushingWriter {
	return &nonFlushingWriter{header: http.Header{}}
}

func (w *nonFlushingWriter) Header() http.Header { return w.header }
func (w *nonFlushingWriter) WriteHeader(c int)   { w.code = c }
func (w *nonFlushingWriter) Write(b []byte) (int, error) {
	return w.buf.Write(b)
}

func TestPumpSSERefusesANonFlushingWriter(t *testing.T) {
	w := newNonFlushingWriter()
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x/stream", http.NoBody)
	opened := false
	httptransport.PumpSSE(w, r, time.Hour, 0, func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		opened = true
		ch := make(chan httptransport.Frame)
		close(ch)
		return ch, nil
	})
	if !opened {
		t.Fatal("the feed is opened before the flusher check")
	}
	if w.code != http.StatusInternalServerError {
		t.Fatalf("got %d", w.code)
	}
	if !strings.Contains(w.buf.String(), "streaming unsupported") {
		t.Fatalf("body: %q", w.buf.String())
	}
}

func TestPumpSSEAnswers500WhenOpenFailsEvenFromZero(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x/stream", http.NoBody)
	w := httptest.NewRecorder()
	httptransport.PumpSSE(w, r, time.Hour, 0, func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		return nil, errors.New("storage down")
	})
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
}

func TestPumpSSEDefaultsKeepAliveWhenNonPositive(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x/stream", http.NoBody)
	w := httptest.NewRecorder()
	open := func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		ch := make(chan httptransport.Frame)
		close(ch)
		return ch, nil
	}
	httptransport.PumpSSE(w, r, 0, 0, open)
	if w.Code != http.StatusOK {
		t.Fatalf("got %d", w.Code)
	}
}

func TestPumpFramesWritesKeepAlivesOnATick(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/x/stream", http.NoBody)
	w := httptest.NewRecorder()
	open := func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		return make(chan httptransport.Frame), nil // never sends, never closes
	}
	httptransport.PumpSSE(w, r, 5*time.Millisecond, 5*time.Millisecond, open)
	if !strings.Contains(w.Body.String(), ": keep-alive") {
		t.Fatalf("expected at least one keep-alive before the context expired, got %q", w.Body.String())
	}
}

func TestPumpFramesEndsOnAFrameWriteFailure(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x/stream", http.NoBody)
	w := newFailWriter()
	frames := make(chan httptransport.Frame, 1)
	frames <- httptransport.Frame{Event: "put", ID: "1", Data: []byte(`{}`)}
	open := func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		return frames, nil
	}
	// Must return promptly: the write failure ends the pump without waiting
	// on the never-closed channel or the keep-alive ticker.
	done := make(chan struct{})
	go func() {
		httptransport.PumpSSE(w, r, time.Hour, 0, open)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a write failure must end the pump immediately")
	}
}

func TestPumpFramesEndsOnAKeepAliveWriteFailure(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x/stream", http.NoBody)
	w := newFailWriter()
	open := func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		return make(chan httptransport.Frame), nil // never sends, never closes
	}
	done := make(chan struct{})
	go func() {
		httptransport.PumpSSE(w, r, 5*time.Millisecond, 0, open)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a keep-alive write failure must end the pump")
	}
}
