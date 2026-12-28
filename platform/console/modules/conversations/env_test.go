package conversations_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	signal "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/signal/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/source"
)

// upstream is a stand-in for the manager: the command surface and the vocabulary.
type upstream struct {
	mu       sync.Mutex
	verbs    []string // "<verb>:<conversation>" in call order
	reads    []map[string]any
	failVerb map[string]bool
	noVocab  bool
	server   *httptest.Server
}

func newUpstream(t *testing.T) *upstream {
	t.Helper()
	u := &upstream{failVerb: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /command/conversations/read", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Reads []map[string]any `json:"reads"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		u.mu.Lock()
		u.reads = append(u.reads, body.Reads...)
		u.mu.Unlock()
		results := []map[string]any{} //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		for _, rd := range body.Reads {
			results = append(results, map[string]any{"conversation": rd["conversation"], "channel": rd["channel"], "outcome": "marked"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	})
	mux.HandleFunc("POST /command/conversations/{name}/{verb}", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("verb") + ":" + r.PathValue("name")
		u.mu.Lock()
		u.verbs = append(u.verbs, key)
		fail := u.failVerb[r.PathValue("verb")]
		u.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"the manager refuses this"}`))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("GET /channel/vocabulary", func(w http.ResponseWriter, _ *http.Request) {
		if u.noVocab {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"revision":"r1","entries":[` +
			`{"kind":"pipeline","name":"zeta","position":"general","icon":"🔧"},` +
			`{"kind":"builtin","name":"agents","description":"list","position":"general"}]}`))
	})
	u.server = httptest.NewServer(mux)
	t.Cleanup(u.server.Close)
	return u
}

func (u *upstream) called(verb string) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []string
	for _, v := range u.verbs {
		if name, ok := strings.CutPrefix(v, verb+":"); ok {
			out = append(out, name)
		}
	}
	return out
}

// submitter is the console's signal identity, recording what it was asked.
type submitter struct {
	mu      sync.Mutex
	source  string
	drop    string
	failing bool
	starts  []signal.StartRequest
	replies []signal.ReplyRequest
}

func (s *submitter) Available() bool { return s.source != "" }
func (s *submitter) Source() string  { return s.source }

func (s *submitter) Start(_ context.Context, r signal.StartRequest) (signal.StartResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failing {
		return signal.StartResult{}, signal.ErrNotFound
	}
	s.starts = append(s.starts, r)
	return signal.StartResult{DropReason: s.drop}, nil
}

func (s *submitter) Reply(_ context.Context, r signal.ReplyRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failing {
		return signal.ErrManagerTooOld
	}
	s.replies = append(s.replies, r)
	return nil
}

// env is the module composed over a static cache, behind the real core gate.
type env struct {
	t        *testing.T
	svc      *core.Services
	h        http.Handler
	up       *upstream
	sub      *submitter
	composed conversations.Composed
}

func compose(t *testing.T, objs ...*kernel.Object) *env {
	t.Helper()
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "cmd-token")
	t.Setenv("AGENTOPS_CRED_CONSOLE_readerSalt", "pepper")
	up := newUpstream(t)
	cfg := coretest.Config()
	cfg.ManagerURL = up.server.URL
	svc := coretest.Services(t, cfg, objs...)
	svc.Settings.AdoptChannels([]string{"console"})
	sub := &submitter{source: "console"}
	composed, err := conversations.Compose(svc, sub)
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	return &env{t: t, svc: svc, h: svc.Handler(), up: up, sub: sub, composed: composed}
}

func (e *env) do(method, path, body string) *httptest.ResponseRecorder {
	return coretest.Do(e.h, method, path, body)
}

func (e *env) get(path string, into any) {
	e.t.Helper()
	coretest.GetJSON(e.t, e.h, path, into)
}

func (e *env) post(path, body string, want int) map[string]any {
	e.t.Helper()
	rec := e.do(http.MethodPost, path, body)
	if rec.Code != want {
		e.t.Fatalf("POST %s = %d %s, want %d", path, rec.Code, rec.Body.String(), want)
	}
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

const (
	tEarly = "2026-08-13T10:00:00Z"
	tLate  = "2026-08-13T11:00:00Z"
)

// joined is an idle conversation with a console thread and a correlation id.
func joined(name string) *kernel.Object {
	return coretest.Obj("conversations", name, "1",
		`{"profileRef":{"name":"ops"},"channelRefs":[{"name":"console"}],"correlationId":"corr-`+name+`"}`,
		`{"threads":[{"channel":"console","threadId":"console-uid-`+name+`"}]}`)
}

// answered is a joined conversation read up to readAt with one answered run.
func answered(name, readAt string) *kernel.Object {
	binding := `{"channel":"console","threadId":"console-uid-` + name + `","readTracked":true`
	if readAt != "" {
		binding += `,"readAt":"` + readAt + `"`
	}
	binding += `}`
	return coretest.Obj("conversations", name, "1",
		`{"profileRef":{"name":"ops"},"channelRefs":[{"name":"console"}]}`,
		`{"phase":"Idle","threads":[`+binding+`],"lastActivity":"`+tLate+`",`+
			`"runs":[{"runId":"r0","status":"succeeded","result":"the fix","finishedAt":"`+tLate+`"}]}`)
}

func closed(name string) *kernel.Object {
	o := joined(name)
	o.Status = json.RawMessage(`{"phase":"Closed","threads":[{"channel":"console","threadId":"console-uid-` + name + `"}]}`)
	return o
}

// composedReaderKey is the key the module derives for identity.
func (e *env) composedReaderKey(identity string) string {
	return source.NewChannels(e.svc.Settings).ReaderKey(identity)
}

// coreChannelConfigReadOnly is the served Channel's config with writes off.
func coreChannelConfigReadOnly() core.ChannelConfig {
	off := false
	return core.ChannelConfig{WriteEnabled: &off}
}

// httptestRecord sends an unauthenticated request and returns the status.
func httptestRecord(e *env, method, path string) int {
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, path, http.NoBody))
	return rec.Code
}
