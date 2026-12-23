package httptransport_test

import (
	"context"
	"encoding/json"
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

type doublePayload struct {
	N int `json:"n"`
}

func newMux(t *testing.T) (*http.ServeMux, command.Transport) {
	t.Helper()
	tr := command.Bind(memory.Open(), "conv")
	cp := command.NewProcessor(tr)
	qp := query.NewProcessor()

	if err := command.Register(cp, func(p doublePayload) (int, error) { return p.N * 2, nil }); err != nil {
		t.Fatal(err)
	}
	if err := command.Register(cp, func(missingPayload) (int, error) {
		return 0, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: "gone"}
	}); err != nil {
		t.Fatal(err)
	}
	if err := query.Register(qp, func(struct{}) ([]string, error) { return []string{"a", "b"}, nil }); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	httptransport.Register(mux,
		httptransport.Binding{Method: "POST", Path: "/double", Handler: httptransport.Sync(cp,
			func(r *http.Request) (doublePayload, error) {
				var p doublePayload
				err := json.NewDecoder(r.Body).Decode(&p)
				return p, err
			},
			func(w http.ResponseWriter, res int) { httptransport.WriteJSON(w, 200, map[string]int{"result": res}) })},
		httptransport.Binding{Method: "POST", Path: "/missing", Handler: httptransport.Sync(cp,
			func(r *http.Request) (missingPayload, error) { return missingPayload{}, nil },
			func(w http.ResponseWriter, res int) { httptransport.WriteJSON(w, 200, map[string]int{"result": res}) })},
		httptransport.Binding{Method: "POST", Path: "/work", Handler: httptransport.Async(cp,
			func(r *http.Request) (doublePayload, error) { return doublePayload{N: 1}, nil },
			func(e command.Execution) string { return "/state/tasks/" + e.ID },
			func(w http.ResponseWriter, e command.Execution) {
				httptransport.WriteJSON(w, 202, map[string]string{"id": e.ID})
			})},
		httptransport.Binding{Method: "GET", Path: "/list", Handler: httptransport.Query(qp,
			func(r *http.Request) (struct{}, error) { return struct{}{}, nil },
			func(w http.ResponseWriter, resp cqrs.QueryResponse[[]string]) {
				httptransport.WriteJSON(w, 200, map[string][]string{"data": resp.Data})
			})},
		httptransport.Binding{Method: "GET", Path: "/state/tasks/{id}", Handler: httptransport.Tracking(tr)},
	)
	return mux, tr
}

type missingPayload struct{}

func do(t *testing.T, mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequestWithContext(context.Background(), method, path, http.NoBody)
	} else {
		r = httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestSyncCommandKeepsItsShape(t *testing.T) {
	mux, _ := newMux(t)
	w := do(t, mux, "POST", "/double", `{"n":21}`)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"result":42}` {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestRefusalMapsToItsStatus(t *testing.T) {
	mux, _ := newMux(t)
	w := do(t, mux, "POST", "/missing", `{}`)
	if w.Code != 404 {
		t.Fatalf("not_found must map to 404, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "gone") {
		t.Fatalf("error body: %s", w.Body.String())
	}
}

func TestAsyncCommandAnswers202WithLocation(t *testing.T) {
	mux, _ := newMux(t)
	w := do(t, mux, "POST", "/work", `{}`)
	if w.Code != 202 {
		t.Fatalf("async must answer 202, got %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if !strings.HasPrefix(loc, "/state/tasks/") {
		t.Fatalf("Location: %q", loc)
	}
}

func TestQueryKeepsItsShape(t *testing.T) {
	mux, _ := newMux(t)
	w := do(t, mux, "GET", "/list", "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"data":["a","b"]}` {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestTrackingReadsStatusByExecutionId(t *testing.T) {
	mux, _ := newMux(t)
	w := do(t, mux, "POST", "/work", `{}`)
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	id := body["id"]
	got := do(t, mux, "GET", "/state/tasks/"+id, "")
	if got.Code != 200 {
		t.Fatalf("tracking: %d %s", got.Code, got.Body.String())
	}
	var status httptransport.TaskStatus
	if err := json.Unmarshal(got.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.ID != id || status.State != command.StateQueued {
		t.Fatalf("status: %+v", status)
	}
}

func TestTrackingOfAConsumedTaskIs404(t *testing.T) {
	mux, _ := newMux(t)
	w := do(t, mux, "GET", "/state/tasks/never-issued", "")
	if w.Code != 404 {
		t.Fatalf("an absent task maps to 404, got %d", w.Code)
	}
}

func TestStatusForTheClosedCodeSet(t *testing.T) {
	cases := map[cqrs.ErrorCode]int{
		cqrs.CodeNotFound:           404,
		cqrs.CodeUnauthorized:       401,
		cqrs.CodeForbidden:          403,
		cqrs.CodeConflict:           409,
		cqrs.CodeUnavailable:        503,
		cqrs.CodeInvalidCommand:     400,
		cqrs.CodePreconditionFailed: 400,
		cqrs.CodeInternal:           500,
	}
	for code, want := range cases {
		if got := httptransport.StatusFor(code); got != want {
			t.Fatalf("StatusFor(%q) = %d, want %d", code, got, want)
		}
	}
}
