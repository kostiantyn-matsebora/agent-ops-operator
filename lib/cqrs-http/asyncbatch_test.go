package httptransport_test

import (
	"encoding/json"
	"net/http"
	"testing"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
)

// batchCmd carries its own deterministic dedup key, the way a converted verb
// names one conversation life's close or one cascade node's delete.
type batchCmd struct {
	Name  string `json:"name"`
	Dedup string `json:"dedup"`
}

func (c batchCmd) IdempotencyKey() string { return c.Dedup }

func batchMux(t *testing.T) (*http.ServeMux, command.Transport) {
	t.Helper()
	tr := command.Bind(memory.Open(), "conv")
	cp := command.NewProcessor(tr)
	if err := command.Register(cp, func(c batchCmd) (struct{}, error) { return struct{}{}, nil }); err != nil {
		t.Fatal(err)
	}
	if err := command.Route(cp, func(c batchCmd) string { return c.Name }); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	httptransport.Register(mux, httptransport.Binding{Method: "POST", Path: "/batch", Handler: httptransport.AsyncBatch(cp,
		func(r *http.Request) ([]batchCmd, error) {
			return []batchCmd{{Name: "a", Dedup: "k1"}, {Name: "a", Dedup: "k2"}}, nil
		},
		func(execs []command.Execution) string {
			if len(execs) == 0 {
				return ""
			}
			return "/state/tasks/" + execs[0].ID
		},
		func(w http.ResponseWriter, execs []command.Execution) {
			ids := make([]string, 0, len(execs))
			for _, e := range execs {
				ids = append(ids, e.ID)
			}
			httptransport.WriteJSON(w, 200, map[string]any{"ok": true, "taskIds": ids})
		})})
	return mux, tr
}

func TestAsyncBatchAnswersTheRoutesOwnShapeAndStatus(t *testing.T) {
	mux, _ := batchMux(t)
	w := do(t, mux, "POST", "/batch", "")
	if w.Code != 200 {
		t.Fatalf("the encoder owns the status: got %d, want 200", w.Code)
	}
	if w.Header().Get("Location") == "" {
		t.Fatal("a Location link to the first task is owed")
	}
	var body struct {
		OK      bool     `json:"ok"`
		TaskIDs []string `json:"taskIds"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || len(body.TaskIDs) != 2 {
		t.Fatalf("both batch members are accepted: %+v", body)
	}
}

func TestAsyncBatchIdempotencyKeySuppressesARepeat(t *testing.T) {
	mux, _ := batchMux(t)
	first := do(t, mux, "POST", "/batch", "")
	second := do(t, mux, "POST", "/batch", "")
	var a, b struct {
		TaskIDs []string `json:"taskIds"`
	}
	_ = json.Unmarshal(first.Body.Bytes(), &a)
	_ = json.Unmarshal(second.Body.Bytes(), &b)
	if len(a.TaskIDs) != 2 || len(b.TaskIDs) != 2 {
		t.Fatalf("both submits accept two: %v %v", a.TaskIDs, b.TaskIDs)
	}
	for i := range a.TaskIDs {
		if a.TaskIDs[i] != b.TaskIDs[i] {
			t.Fatalf("the deterministic dedup key must reuse the task, got %q then %q", a.TaskIDs[i], b.TaskIDs[i])
		}
	}
}
