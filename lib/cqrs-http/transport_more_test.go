package httptransport_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

// errReader is a body that always fails to read, exercising DecodeJSON's
// read-failure branch.
type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("broken connection") }

func TestEncodeJSONWritesTheDataAt200(t *testing.T) {
	w := httptest.NewRecorder()
	httptransport.EncodeJSON(w, cqrs.QueryResponse[[]string]{Data: []string{"a", "b"}})
	if w.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", w.Code)
	}
	if strings.TrimSpace(w.Body.String()) != `["a","b"]` {
		t.Fatalf("body: %q", w.Body.String())
	}
}

func TestDecodeJSONParsesTheBody(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", strings.NewReader(`{"n":7}`))
	got, err := httptransport.DecodeJSON[doublePayload](r)
	if err != nil {
		t.Fatal(err)
	}
	if got.N != 7 {
		t.Fatalf("got %+v", got)
	}
}

func TestDecodeJSONRefusesInvalidJSON(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", strings.NewReader(`{bad`))
	if _, err := httptransport.DecodeJSON[doublePayload](r); err == nil {
		t.Fatal("malformed JSON must be refused")
	}
}

func TestDecodeJSONRefusesAReadFailure(t *testing.T) {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", http.NoBody)
	r.Body = io.NopCloser(errReader{})
	if _, err := httptransport.DecodeJSON[doublePayload](r); err == nil {
		t.Fatal("a body read failure must be refused")
	}
}

// decodeErrMux wires a Sync route whose decode step can be told to fail
// either with a typed cqrs.Error or a plain error, and whose handler can be
// told to fail either with a command sentinel or a plain error — exercising
// writeDecodeError's and writeError's remaining branches.
func decodeErrMux(t *testing.T, decodeErr error, handlerErr error) *http.ServeMux {
	t.Helper()
	tr := command.Bind(memory.Open(), "conv")
	cp := command.NewProcessor(tr)
	if err := command.Register(cp, func(p doublePayload) (int, error) { return 0, handlerErr }); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	httptransport.Register(mux, httptransport.Binding{Method: "POST", Path: "/route", Handler: httptransport.Sync(cp,
		func(r *http.Request) (doublePayload, error) {
			if decodeErr != nil {
				return doublePayload{}, decodeErr
			}
			return doublePayload{}, nil
		},
		func(w http.ResponseWriter, res int) { httptransport.WriteJSON(w, 200, map[string]int{"result": res}) })})
	return mux
}

func TestSyncDecodeErrorWithATypedCodeKeepsIt(t *testing.T) {
	mux := decodeErrMux(t, &cqrs.Error{Code: cqrs.CodeForbidden, Detail: "scoped out"}, nil)
	w := do(t, mux, "POST", "/route", "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("a typed decode refusal must keep its code, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "scoped out") {
		t.Fatalf("body: %s", w.Body.String())
	}
}

func TestSyncDecodeErrorWithAPlainErrorIs400(t *testing.T) {
	mux := decodeErrMux(t, errors.New("cannot parse"), nil)
	w := do(t, mux, "POST", "/route", "")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a plain decode error must be a 400, got %d", w.Code)
	}
}

func TestSyncHandlerErrorWrappingACommandSentinelIs400(t *testing.T) {
	mux := decodeErrMux(t, nil, fmt.Errorf("missing field: %w", command.ErrInvalidRequest))
	w := do(t, mux, "POST", "/route", "")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("command.ErrInvalidRequest must map to 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestSyncHandlerPlainErrorIs500(t *testing.T) {
	mux := decodeErrMux(t, nil, errors.New("boom"))
	w := do(t, mux, "POST", "/route", "")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("an unrecognized error must be an internal refusal, got %d", w.Code)
	}
}

func TestQueryDefaultEncoderIsEncodeJSON(t *testing.T) {
	qp := query.NewProcessor()
	if err := query.Register(qp, func(struct{}) ([]string, error) { return []string{"x"}, nil }); err != nil {
		t.Fatal(err)
	}
	h := httptransport.Query[struct{}, []string](qp,
		func(r *http.Request) (struct{}, error) { return struct{}{}, nil }, nil)
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/q", http.NoBody)
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `["x"]` {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestQueryDecodeErrorIs400(t *testing.T) {
	qp := query.NewProcessor()
	h := httptransport.Query[struct{}, []string](qp,
		func(r *http.Request) (struct{}, error) { return struct{}{}, errors.New("bad params") }, nil)
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/q", http.NoBody)
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a query decode error must be a 400, got %d", w.Code)
	}
}

func TestQueryProcessErrorMapsToItsStatus(t *testing.T) {
	qp := query.NewProcessor() // nothing registered
	h := httptransport.Query[struct{}, []string](qp,
		func(r *http.Request) (struct{}, error) { return struct{}{}, nil }, nil)
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/q", http.NoBody)
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("an unregistered query type must refuse not_found, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAsyncBatchWithNilLocationAndEncodeDefaultsToAccepted(t *testing.T) {
	tr := command.Bind(memory.Open(), "conv")
	cp := command.NewProcessor(tr)
	if err := command.Register(cp, func(c batchCmd) (struct{}, error) { return struct{}{}, nil }); err != nil {
		t.Fatal(err)
	}
	if err := command.Route(cp, func(c batchCmd) string { return c.Name }); err != nil {
		t.Fatal(err)
	}
	h := httptransport.AsyncBatch[batchCmd](cp,
		func(r *http.Request) ([]batchCmd, error) {
			return []batchCmd{{Name: "a", Dedup: "k1"}}, nil
		}, nil, nil)
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/batch", http.NoBody)
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != http.StatusAccepted {
		t.Fatalf("with no encoder the answer is a plain 202, got %d", w.Code)
	}
	if w.Header().Get("Location") != "" {
		t.Fatalf("with no location func, no Location header is set, got %q", w.Header().Get("Location"))
	}
}

func TestAsyncBatchDecodeErrorIs400(t *testing.T) {
	cp := command.NewProcessor(nil)
	h := httptransport.AsyncBatch[batchCmd](cp,
		func(r *http.Request) ([]batchCmd, error) { return nil, errors.New("bad batch") }, nil, nil)
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/batch", http.NoBody)
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("a batch decode error must be a 400, got %d", w.Code)
	}
}

func TestAsyncBatchProcessErrorOnAnUnregisteredCommandMapsToItsStatus(t *testing.T) {
	tr := command.Bind(memory.Open(), "conv")
	cp := command.NewProcessor(tr) // batchCmd never registered
	h := httptransport.AsyncBatch[batchCmd](cp,
		func(r *http.Request) ([]batchCmd, error) {
			return []batchCmd{{Name: "a", Dedup: "k1"}}, nil
		}, nil, nil)
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/batch", http.NoBody)
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("an unregistered command must refuse not_found, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAsyncDecodeErrorIs400(t *testing.T) {
	cp := command.NewProcessor(nil)
	h := httptransport.Async[doublePayload](cp,
		func(r *http.Request) (doublePayload, error) { return doublePayload{}, errors.New("bad") },
		func(e command.Execution) string { return "" }, nil)
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/work", http.NoBody)
	w := httptest.NewRecorder()
	h(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("an async decode error must be a 400, got %d", w.Code)
	}
}
