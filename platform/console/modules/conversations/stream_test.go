package conversations_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

func composeLive(t *testing.T) (*env, *coretest.LiveSource) {
	t.Helper()
	t.Setenv("AGENTOPS_CRED_CONSOLE_readerSalt", "pepper")
	up := newUpstream(t)
	cfg := coretest.Config()
	cfg.ManagerURL = up.server.URL
	svc, src := coretest.LiveServices(t, cfg, joined("c1"))
	svc.Settings.AdoptChannels([]string{"console"})
	composed, err := conversations.Compose(svc, &submitter{source: "console"})
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, svc: svc, h: svc.Handler(), up: up, composed: composed}, src
}

// EVERY EVENT CARRIES ITS CONTENT: a change brings the row and the view the
// snapshots serve, a delete only its identity, a transcript append the whole
// message, and a vocabulary change no payload at all.
func TestTheStreamCarriesConversationMessageAndVocabularyEvents(t *testing.T) {
	e, src := composeLive(t)
	s := coretest.OpenStream(t, e.h)

	src.Emit(t, "MODIFIED", answered("c1", ""))
	s.WaitFor(t, "the conversation event", func(b string) bool { return strings.Contains(b, "event: conversation") })
	ev := coretest.Events(t, s.Body(), "conversation")[0]
	row, view := ev["row"].(map[string]any), ev["view"].(map[string]any)
	if ev["type"] != "MODIFIED" || row["name"] != "c1" || row["runCount"] != float64(1) || row["runs"] != nil {
		t.Fatalf("a row carries the count and never the runs: %v", ev)
	}
	if conv := view["conversation"].(map[string]any); conv["name"] != "c1" || conv["runs"] == nil {
		t.Fatalf("the view carries the runs: %v", view)
	}

	src.Emit(t, "DELETED", answered("c1", ""))
	s.WaitFor(t, "the delete", func(b string) bool { return strings.Contains(b, `"type":"DELETED"`) })
	for _, ev := range coretest.Events(t, s.Body(), "conversation") {
		if ev["type"] == "DELETED" && (ev["row"] != nil || ev["view"] != nil || ev["name"] != "c1") {
			t.Fatalf("a delete carries its identity alone: %v", ev)
		}
	}

	thread := "console-uid-c1"
	if err := e.composed.Receiver.ReceiveOp(t.Context(), contract.Op{
		ID: "s1", Channel: "console", Kind: contract.OpSend, ThreadID: &thread,
		Message: &contract.OpMessage{Kind: "answer", Body: "hello"},
	}); err != nil {
		t.Fatal(err)
	}
	s.WaitFor(t, "the message event", func(b string) bool { return strings.Contains(b, "event: message") })
	if m := coretest.Events(t, s.Body(), "message")[0]; m["text"] != "hello" || m["thread"] != thread {
		t.Fatalf("a transcript append travels whole: %v", m)
	}

	// the first revision is only observed, a CHANGE wakes the browser
	e.composed.Receiver.NoteVocabularyRevision("r1")
	e.composed.Receiver.NoteVocabularyRevision("r2")
	s.WaitFor(t, "the vocabulary event", func(b string) bool { return strings.Contains(b, "event: vocabulary") })
	if got := len(coretest.Events(t, s.Body(), "vocabulary")); got != 1 {
		t.Fatalf("one wake for one change, got %d", got)
	}
}

func TestComposingTwiceIsRefusedAndNamesTheModule(t *testing.T) {
	e := compose(t)
	if _, err := conversations.Compose(e.svc, e.sub); err == nil || !strings.Contains(err.Error(), "conversations") {
		t.Fatalf("a second composition must be refused, got %v", err)
	}
}

func TestTheModuleComposesAloneAndIsListed(t *testing.T) {
	e := compose(t)
	mods := e.svc.Registry.List().Modules
	if len(mods) != 1 || mods[0].ID != "conversations" {
		t.Fatalf("modules = %+v", mods)
	}
	if e.composed.Counts == nil || e.composed.Receiver == nil {
		t.Fatal("the module offers its counts and its op receiver")
	}
}

func TestEveryRouteRequiresAuthentication(t *testing.T) {
	e := compose(t, joined("a"))
	for _, route := range []string{
		"GET /api/conversations/", "GET /api/conversations/a", "GET /api/conversations/a/graph",
		"GET /api/conversations/sources", "GET /api/conversations/vocabulary", "GET /api/conversations/channel-feed",
		"POST /api/conversations/start", "POST /api/conversations/close", "POST /api/conversations/read",
		"POST /api/conversations/a/reopen",
	} {
		method, path, _ := strings.Cut(route, " ")
		rec := httptestRecord(e, method, path)
		if rec != 401 {
			t.Fatalf("%s = %d without credentials, want 401", route, rec)
		}
	}
}

// A conversation APPEARING is published with the row the list serves for it, so
// the browser can insert it: same projection, same fields.
func TestAnAddedEventCarriesTheRowTheListServes(t *testing.T) {
	e, src := composeLive(t)
	s := coretest.OpenStream(t, e.h)

	src.Emit(t, "ADDED", answered("fresh", ""))
	s.WaitFor(t, "the added event", func(b string) bool { return strings.Contains(b, `"type":"ADDED"`) })
	var added map[string]any
	for _, ev := range coretest.Events(t, s.Body(), "conversation") {
		if ev["type"] == "ADDED" {
			added, _ = ev["row"].(map[string]any)
		}
	}
	if added == nil {
		t.Fatal("an ADDED event carries a row")
	}
	var page contract.Page
	e.get("/api/conversations/", &page)
	var listed map[string]any
	for _, it := range page.Items {
		if it.Name == "fresh" {
			b, _ := json.Marshal(it)
			_ = json.Unmarshal(b, &listed)
		}
	}
	if listed == nil {
		t.Fatalf("the list holds the conversation: %+v", page.Items)
	}
	for _, k := range []string{"phase", "lastActivity", "threads", "created", "runCount", "joined"} {
		if added[k] == nil && listed[k] != nil {
			t.Fatalf("the ADDED row lacks %q the list row carries: %v", k, added)
		}
	}
	if added["phase"] != "Idle" || added["lastActivity"] != tLate {
		t.Fatalf("phase/lastActivity: %v", added)
	}
}
