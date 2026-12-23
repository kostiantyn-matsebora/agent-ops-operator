package httptransport_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

func TestServeSSEPumpsFramesAndResyncsOnClose(t *testing.T) {
	open := func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		ch := make(chan httptransport.Frame, 1)
		ch <- httptransport.Frame{Event: "put", Data: []byte(`{"n":1}`)}
		close(ch)
		return ch, nil
	}
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/state/x/stream", http.NoBody)
	w := httptest.NewRecorder()
	httptransport.ServeSSE(w, r, time.Hour, 0, open)

	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type: %q", ct)
	}
	body := w.Body.String()
	if !strings.Contains(body, "event: put") || !strings.Contains(body, `{"n":1}`) {
		t.Fatalf("frame missing: %q", body)
	}
	if !strings.Contains(body, "event: resync") {
		t.Fatalf("a closed feed must resync: %q", body)
	}
}

func TestServeSSEResyncsOnAStaleCursor(t *testing.T) {
	open := func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		if resume == "stale" {
			return nil, context.DeadlineExceeded
		}
		ch := make(chan httptransport.Frame)
		close(ch)
		return ch, nil
	}
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/state/x/stream?since=stale", http.NoBody)
	w := httptest.NewRecorder()
	httptransport.ServeSSE(w, r, time.Hour, 0, open)
	if !strings.Contains(w.Body.String(), "event: resync") {
		t.Fatalf("a stale cursor must resync: %q", w.Body.String())
	}
}

func TestServeSSERefusesAnUnknownParameter(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/state/x/stream?bogus=1", http.NoBody)
	w := httptest.NewRecorder()
	httptransport.ServeSSE(w, r, time.Hour, 0, func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		t.Fatal("open must not run for an unknown parameter")
		return nil, errOpenMustNotRun
	})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "unknown query parameter") {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}

var errOpenMustNotRun = errors.New("open must not run")

type streamParams struct {
	Since string
}

func TestStreamBindingServesARegisteredFeed(t *testing.T) {
	p := query.NewProcessor()
	err := query.RegisterStream(p, func(ctx context.Context, q streamParams) (<-chan string, error) {
		ch := make(chan string, 1)
		ch <- "hello"
		close(ch)
		return ch, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h := httptransport.Stream(p,
		func(r *http.Request, resume string) (streamParams, error) { return streamParams{Since: resume}, nil },
		func(s string) httptransport.Frame {
			return httptransport.Frame{Event: "activity", Data: []byte(`"` + s + `"`)}
		},
		time.Hour)

	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/activity/stream", http.NoBody)
	w := httptest.NewRecorder()
	h(w, r)
	body := w.Body.String()
	if !strings.Contains(body, "event: activity") || !strings.Contains(body, `"hello"`) {
		t.Fatalf("feed missing: %q", body)
	}
}

func TestExecuteStreamUnknownTypeIsRefused(t *testing.T) {
	p := query.NewProcessor()
	_, err := query.ExecuteStream[streamParams, string](p, context.Background(), streamParams{})
	if err == nil {
		t.Fatal("an unregistered stream type must be refused")
	}
	var qe *cqrs.Error
	if !errorAs(err, &qe) || qe.Code != cqrs.CodeNotFound {
		t.Fatalf("want not_found, got %v", err)
	}
}

func errorAs(err error, target **cqrs.Error) bool {
	return errors.As(err, target)
}
func TestPumpSSEAcceptsParametersOtherThanSince(t *testing.T) {
	open := func(ctx context.Context, resume string) (<-chan httptransport.Frame, error) {
		ch := make(chan httptransport.Frame, 1)
		ch <- httptransport.Frame{Event: "op", ID: "1", Data: []byte(`{}`)}
		close(ch)
		return ch, nil
	}
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x/stream?adapter=console", http.NoBody)
	w := httptest.NewRecorder()
	httptransport.PumpSSE(w, r, time.Hour, 0, open)

	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "event: op") {
		t.Fatalf("PumpSSE refused a stream parameter: %d %q", w.Code, w.Body.String())
	}
}
