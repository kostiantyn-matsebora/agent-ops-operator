package conversations_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/trigger"
)

type managerCall struct {
	Path, Auth string
	Body       map[string]any
}

type fakeManager struct {
	mu    sync.Mutex
	calls []managerCall
}

func (f *fakeManager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.calls = append(f.calls, managerCall{Path: r.Method + " " + r.URL.Path, Auth: r.Header.Get("Authorization"), Body: body})
	f.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/read") {
		_, _ = w.Write([]byte(`{"results":[{"conversation":"c1","channel":"console","outcome":"advanced"}]}`))
		return
	}
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"ok":true,"invocationId":"i-1"}`))
}

func (f *fakeManager) recorded() []managerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]managerCall(nil), f.calls...)
}

// rig serves the action routes the way the backend will: behind a stand-in for
// the gate that sets the identity (forwarded header), as core's Gate does.
func rig(t *testing.T, token string) (*fakeManager, *httptest.Server) {
	t.Helper()
	if token != "" {
		t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", token)
	}
	f := &fakeManager{}
	mgr := httptest.NewServer(f)
	t.Cleanup(mgr.Close)
	cmd := conversations.NewCommander(&core.Config{ManagerURL: mgr.URL})

	mux := http.NewServeMux()
	for _, action := range []string{contract.ActionClose, contract.ActionReopen, contract.ActionDelete, contract.ActionResetContext} {
		mux.Handle("POST /api/conversations/{name}/"+action, trigger.Action(cmd, action))
	}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, core.WithIdentity(r, core.ForwardedIdentity(r)))
	}))
	t.Cleanup(front.Close)
	return f, front
}

func post(t *testing.T, base, path, identity string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, base+path, http.NoBody)
	if identity != "" {
		req.Header.Set("X-Forwarded-Email", identity)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// assertCommand checks one action end to end: the manager gets exactly one
// command, on the verb's path, bearing the command credential, with the
// forwarded identity as actor — and with no identity it gets nothing at all.
func assertCommand(t *testing.T, action, verb string) {
	t.Helper()
	f, front := rig(t, "cmd-secret")
	path := "/api/conversations/brave-otter/" + action

	if code, body := post(t, front.URL, path, ""); code != http.StatusForbidden {
		t.Fatalf("%s with no identity = %d %s, want 403", action, code, body)
	}
	if n := len(f.recorded()); n != 0 {
		t.Fatalf("an unattributable %s reached the manager (%d calls)", action, n)
	}

	if code, body := post(t, front.URL, path, "alice@example.test"); code != http.StatusAccepted {
		t.Fatalf("%s = %d %s", action, code, body)
	}
	calls := f.recorded()
	if len(calls) != 1 {
		t.Fatalf("%s made %d manager calls, want 1", action, len(calls))
	}
	c := calls[0]
	if c.Path != "POST /command/conversations/brave-otter/"+verb || c.Auth != "Bearer cmd-secret" || c.Body["actor"] != "alice@example.test" {
		t.Fatalf("%s call = %+v", action, c)
	}
}

func TestCloseIsACommandWithTheForwardedActor(t *testing.T) {
	assertCommand(t, contract.ActionClose, "close")
}

func TestReopenIsACommandWithTheForwardedActor(t *testing.T) {
	assertCommand(t, contract.ActionReopen, "reopen")
}

func TestDeleteIsACommandWithTheForwardedActor(t *testing.T) {
	assertCommand(t, contract.ActionDelete, "delete")
}

func TestResetContextIsACommandWithTheForwardedActor(t *testing.T) {
	assertCommand(t, contract.ActionResetContext, "reset-context")
}

func TestMarkReadIsACommandNamingConversationAndChannel(t *testing.T) {
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "cmd-secret")
	f := &fakeManager{}
	mgr := httptest.NewServer(f)
	defer mgr.Close()
	cmd := conversations.NewCommander(&core.Config{ManagerURL: mgr.URL})

	if _, err := cmd.MarkRead(t.Context(), "", nil); !errors.Is(err, contract.ErrNoActor) {
		t.Fatalf("a mark with no actor = %v, want ErrNoActor", err)
	}
	if n := len(f.recorded()); n != 0 {
		t.Fatalf("an unattributable mark reached the manager (%d calls)", n)
	}
	out, err := cmd.MarkRead(t.Context(), "alice", []contract.ReadMark{{Conversation: "c1", Channel: "console", ReadAt: "2026-01-02T03:04:05Z", Reader: "key", Rewind: true}})
	if err != nil || len(out) != 1 || out[0].Outcome != "advanced" {
		t.Fatalf("MarkRead = %+v, %v", out, err)
	}
	c := f.recorded()[0]
	reads := c.Body["reads"].([]any)[0].(map[string]any)
	if c.Path != "POST /command/conversations/read" || c.Body["actor"] != "alice" ||
		reads["conversation"] != "c1" || reads["channel"] != "console" || reads["reader"] != "key" || reads["rewind"] != true {
		t.Fatalf("call = %+v", c)
	}
}

func TestWithoutACredentialEveryCommandIsUnavailableAndNothingIsCalled(t *testing.T) {
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "") // absent: an empty projection is no credential
	f, front := rig(t, "")
	if code, body := post(t, front.URL, "/api/conversations/c1/close", "alice"); code != http.StatusServiceUnavailable || !strings.Contains(body, "command credential") {
		t.Fatalf("close without a credential = %d %s, want 503 naming it", code, body)
	}
	if n := len(f.recorded()); n != 0 {
		t.Fatalf("%d calls made without a credential", n)
	}
}

func TestTheCredentialIsReadFreshSoALateProjectionTakesEffect(t *testing.T) {
	f, front := rig(t, "")
	if code, _ := post(t, front.URL, "/api/conversations/c1/close", "alice"); code != http.StatusServiceUnavailable {
		t.Fatalf("before the credential: %d", code)
	}
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "late")
	if code, _ := post(t, front.URL, "/api/conversations/c1/close", "alice"); code != http.StatusAccepted {
		t.Fatalf("after the credential: %d", code)
	}
	if got := f.recorded(); len(got) != 1 || got[0].Auth != "Bearer late" {
		t.Fatalf("calls = %+v", got)
	}
}

func TestAnActionOutsideTheClosedSetIsRefusedBeforeAnyCall(t *testing.T) {
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "x")
	f := &fakeManager{}
	mgr := httptest.NewServer(f)
	defer mgr.Close()
	err := conversations.NewCommander(&core.Config{ManagerURL: mgr.URL}).Act(t.Context(), "purge", "c1", "alice")
	if !errors.Is(err, contract.ErrUnknownAction) || len(f.recorded()) != 0 {
		t.Fatalf("err = %v, calls = %d", err, len(f.recorded()))
	}
}
