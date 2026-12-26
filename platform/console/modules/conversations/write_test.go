package conversations_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

type batchBody struct {
	Results []contract.Result `json:"results"`
	Closed  int               `json:"closed"`
	Deleted int               `json:"deleted"`
	Marked  int               `json:"marked"`
	Skipped int               `json:"skipped"`
	Failed  int               `json:"failed"`
}

func (e *env) batch(path, body string) batchBody {
	e.t.Helper()
	rec := e.do(http.MethodPost, path, body)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("POST %s = %d %s", path, rec.Code, rec.Body.String())
	}
	var out batchBody
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func outcomesOf(b batchBody) map[string]contract.Result {
	out := map[string]contract.Result{}
	for _, r := range b.Results {
		out[r.Name] = r
	}
	return out
}

func TestBulkCloseClosesJoinedConversationsAndNeverPostsAChatMessage(t *testing.T) {
	e := compose(t, joined("a"), joined("b"), joined("c"))
	out := e.batch("/api/conversations/close", `{"names":["a","b","c"]}`)
	if out.Closed != 3 || out.Skipped != 0 || out.Failed != 0 {
		t.Fatalf("totals: %+v", out)
	}
	if got := e.up.called("close"); len(got) != 3 {
		t.Fatalf("one close command per conversation, got %v", got)
	}
	if len(e.sub.starts)+len(e.sub.replies) != 0 {
		t.Fatal("closing must never post a signal")
	}
}

func TestBulkCloseSkipsWhatItCannotCloseAndClosesTheRest(t *testing.T) {
	observed := coretest.Obj("conversations", "observed", "1", `{"profileRef":{"name":"ops"}}`,
		`{"threads":[{"channel":"telegram","threadId":"55"}]}`)
	working := coretest.Obj("conversations", "busy", "1", `{"profileRef":{"name":"ops"}}`,
		`{"phase":"Working","inflight":{"runId":"r1"},"threads":[{"channel":"console","threadId":"t"}]}`)
	member := caused(joined("member"), "uid-root", "triage")
	e := compose(t, joined("a"), observed, working, member)
	out := e.batch("/api/conversations/close", `{"names":["a","observed","busy","member","ghost"]}`)
	res := outcomesOf(out)
	if out.Closed != 1 || out.Skipped != 3 || out.Failed != 1 {
		t.Fatalf("one bad row must never fail the batch: %+v", out)
	}
	if !strings.Contains(res["observed"].Reason, "channels[]") || !strings.Contains(res["busy"].Reason, "working") ||
		!strings.Contains(res["member"].Reason, "close uid-root instead") || res["ghost"].Outcome != contract.OutcomeFailed {
		t.Fatalf("each skip names its reason: %+v", res)
	}
	// the opt-in abandons an in-progress run
	out = e.batch("/api/conversations/close", `{"names":["busy"],"includeWorking":true}`)
	if out.Closed != 1 {
		t.Fatalf("includeWorking must close a working conversation: %+v", out)
	}
}

func TestBatchesAreBoundedAndNeedNames(t *testing.T) {
	e := compose(t)
	e.post("/api/conversations/close", `{"names":[]}`, http.StatusBadRequest)
	e.post("/api/conversations/close", `not json`, http.StatusBadRequest)
	var many []string //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	for range 51 {
		many = append(many, `"x"`)
	}
	body := `{"names":[` + strings.Join(many, ",") + `]}`
	for _, path := range []string{"close", "delete", "read", "unread"} {
		got := e.post("/api/conversations/"+path, body, http.StatusBadRequest)
		if !strings.Contains(got["error"].(string), "limited to 50") {
			t.Fatalf("%s: the blast radius is one screen: %v", path, got)
		}
	}
}

func TestACommandWithNoCredentialIsSkippedNotFailed(t *testing.T) {
	e := compose(t, joined("a"))
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "")
	out := e.batch("/api/conversations/close", `{"names":["a"]}`)
	if out.Skipped != 1 || !strings.Contains(out.Results[0].Reason, "command credential") {
		t.Fatalf("the missing credential is named as the fix: %+v", out)
	}
}

func TestAFailingCommandIsRecordedAndTheWalkContinues(t *testing.T) {
	e := compose(t, joined("a"), joined("b"))
	e.up.failVerb["close"] = true
	out := e.batch("/api/conversations/close", `{"names":["a","b"]}`)
	if out.Failed != 2 || len(e.up.called("close")) != 2 {
		t.Fatalf("every name is attempted: %+v", out)
	}
}

func TestBulkDeleteReclaimsOnlyClosedConversations(t *testing.T) {
	member := caused(closed("member"), "uid-root", "triage")
	deleting := closed("going")
	deleting.Metadata.DeletionTimestamp = "2026-08-12T10:00:00Z"
	e := compose(t, closed("old"), joined("live"), member, deleting)
	out := e.batch("/api/conversations/delete", `{"names":["old","live","member","going","ghost"]}`)
	res := outcomesOf(out)
	if out.Deleted != 1 || out.Skipped != 3 || out.Failed != 1 {
		t.Fatalf("totals: %+v", out)
	}
	if !strings.Contains(res["live"].Reason, "close it first") || !strings.Contains(res["member"].Reason, "delete uid-root") ||
		res["going"].Reason != "already deleting" {
		t.Fatalf("a delete never closes on the way through: %+v", res)
	}
	if got := e.up.called("delete"); len(got) != 1 || got[0] != "old" {
		t.Fatalf("only the closed one is sent: %v", got)
	}
	if len(e.up.called("close")) != 0 {
		t.Fatal("deleting must not close")
	}
}

func TestReopenAndResetContextAnswerEachRefusalApart(t *testing.T) {
	e := compose(t, closed("old"), joined("live"))
	e.post("/api/conversations/ghost/reopen", "", http.StatusNotFound)
	if got := e.post("/api/conversations/live/reopen", "", http.StatusConflict); !strings.Contains(got["error"].(string), "only a closed conversation") {
		t.Fatalf("%v", got)
	}
	if got := e.post("/api/conversations/old/reopen", "", http.StatusOK); got["outcome"] != "reopened" || got["name"] != "old" {
		t.Fatalf("%v", got)
	}
	e.post("/api/conversations/ghost/reset-context", "", http.StatusNotFound)
	if got := e.post("/api/conversations/live/reset-context", "", http.StatusAccepted); got["outcome"] != "reset-context" {
		t.Fatalf("%v", got)
	}
	// the manager's refusal is passed through, not flattened
	e.up.failVerb["reset-context"] = true
	if got := e.post("/api/conversations/live/reset-context", "", http.StatusConflict); !strings.Contains(got["error"].(string), "refuses") {
		t.Fatalf("the manager names why: %v", got)
	}
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "")
	e.post("/api/conversations/old/reopen", "", http.StatusServiceUnavailable)
}

func TestAWriteIsRefusedWhenTheConsoleIsReadOnly(t *testing.T) {
	e := compose(t, joined("a"))
	e.svc.Settings.Adopt(coreChannelConfigReadOnly())
	for _, path := range []string{"/api/conversations/close", "/api/conversations/start", "/api/conversations/a/messages"} {
		if rec := e.do(http.MethodPost, path, `{"names":["a"],"task":"x","text":"x"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 403 naming the write permission", path, rec.Code)
		}
	}
	if len(e.up.called("close")) != 0 {
		t.Fatal("a refused write reaches nothing")
	}
	// marking read is NOT a write: a read-only console is where an unread badge earns its keep
	e.post("/api/conversations/read", `{"names":["a"]}`, http.StatusOK)
}

func TestStartingNeedsATaskAnAvailableSourceAndAClaim(t *testing.T) {
	e := compose(t, coretest.Install()...)
	e.sub.source = "cluster-events"
	e.post("/api/conversations/start", `{"task":"   "}`, http.StatusBadRequest)
	e.post("/api/conversations/start", `{`, http.StatusBadRequest)
	if got := e.post("/api/conversations/start", `{"task":"x","source":"elsewhere"}`, http.StatusBadRequest); !strings.Contains(got["error"].(string), "only from source cluster-events") {
		t.Fatalf("%v", got)
	}
	got := e.post("/api/conversations/start", `{"task":"restart the pod"}`, http.StatusAccepted)
	if got["source"] != "cluster-events" || len(e.sub.starts) != 1 || e.sub.starts[0].Task != "restart the pod" ||
		e.sub.starts[0].Sender != "token" || e.sub.starts[0].Channel != "console" || e.sub.starts[0].Reader == "" {
		t.Fatalf("a start posts through the signal identity, attributed: %v %+v", got, e.sub.starts)
	}
	// an unclaimed source is refused BEFORE posting, with the reason
	e.sub.source = "orphan"
	got = e.post("/api/conversations/start", `{"task":"x"}`, http.StatusConflict)
	if got["reason"] != "NoPipelineClaim" || !strings.Contains(got["fix"].(string), "orphan") || len(e.sub.starts) != 1 {
		t.Fatalf("%v", got)
	}
	// the manager's drop reason is the answer, and a failed post is a bad gateway
	e.sub.source, e.sub.drop = "cluster-events", "no pipeline answers"
	if got = e.post("/api/conversations/start", `{"task":"x"}`, http.StatusConflict); got["error"] != "no pipeline answers" {
		t.Fatalf("%v", got)
	}
	e.sub.drop, e.sub.failing = "", true
	e.post("/api/conversations/start", `{"task":"x"}`, http.StatusBadGateway)
	e.sub.failing, e.sub.source = false, ""
	e.post("/api/conversations/start", `{"task":"x"}`, http.StatusConflict)
}

func TestReplyingPostsASignalLeavesALocalBubbleAndStampsTheRepliersOwnWatermark(t *testing.T) {
	e := compose(t, answered("c1", ""))
	obj := e.svc.Cache.Get("conversations", "c1")
	obj.Metadata.UID = "uid-c1"
	obj.Spec = json.RawMessage(strings.Replace(string(obj.Spec), `"profileRef"`, `"correlationId":"corr-1","profileRef"`, 1))
	got := e.post("/api/conversations/c1/messages", `{"text":"  restart it  "}`, http.StatusAccepted)
	if got["kind"] != contract.MsgLocal || got["pending"] != true || got["text"] != "restart it" {
		t.Fatalf("the typed message is a pending local bubble: %v", got)
	}
	if len(e.sub.replies) != 1 {
		t.Fatalf("one reply signal: %+v", e.sub.replies)
	}
	r := e.sub.replies[0]
	if r.CorrelationID != "corr-1" || r.ConversationID != "uid-c1" || r.Sender != "token" || r.Channel != "console" {
		t.Fatalf("the reply carries the conversation's own correlation and identity: %+v", r)
	}
	if len(e.up.reads) != 1 || e.up.reads[0]["conversation"] != "c1" || e.up.reads[0]["reader"] == "" {
		t.Fatalf("your own message advances YOUR watermark: %+v", e.up.reads)
	}
	var d contract.Detail
	e.get("/api/conversations/c1", &d)
	pending := false
	for _, m := range d.Transcript {
		pending = pending || (m.Kind == contract.MsgLocal && m.Text == "restart it")
	}
	if !pending {
		t.Fatalf("the bubble is on the transcript: %+v", d.Transcript)
	}
}

func TestReplyingRefusesEachCaseWithItsOwnStatus(t *testing.T) {
	observed := coretest.Obj("conversations", "observed", "1", `{"profileRef":{"name":"ops"},"correlationId":"c"}`,
		`{"threads":[{"channel":"telegram","threadId":"55"}]}`)
	oldOne := coretest.Obj("conversations", "old", "1", `{"profileRef":{"name":"ops"}}`,
		`{"threads":[{"channel":"console","threadId":"t"}]}`)
	e := compose(t, observed, oldOne, joined("ok"))
	e.post("/api/conversations/ghost/messages", `{"text":"x"}`, http.StatusNotFound)
	e.post("/api/conversations/ok/messages", `{"text":" "}`, http.StatusBadRequest)
	e.post("/api/conversations/ok/messages", `nope`, http.StatusBadRequest)
	if got := e.post("/api/conversations/observed/messages", `{"text":"x"}`, http.StatusConflict); !strings.Contains(got["error"].(string), "channels[]") {
		t.Fatalf("joined is checked first, and says how to join: %v", got)
	}
	if got := e.post("/api/conversations/old/messages", `{"text":"x"}`, http.StatusConflict); !strings.Contains(got["error"].(string), "correlation") {
		t.Fatalf("%v", got)
	}
	e.sub.failing = true
	if got := e.post("/api/conversations/ok/messages", `{"text":"x"}`, http.StatusConflict); !strings.Contains(got["error"].(string), "held back") {
		t.Fatalf("a held-back reply names the reason, not a generic upstream failure: %v", got)
	}
	if len(e.sub.replies) != 0 {
		t.Fatal("nothing was posted")
	}
}

func TestMarkReadSendsTheConversationsOwnWatermarkAndOnlyForJoinedThreads(t *testing.T) {
	observed := coretest.Obj("conversations", "observed", "1", `{"profileRef":{"name":"ops"}}`,
		`{"threads":[{"channel":"telegram","threadId":"55"}]}`)
	e := compose(t, answered("a", tEarly), observed)
	out := e.batch("/api/conversations/read", `{"names":["a","observed","ghost"]}`)
	res := outcomesOf(out)
	if out.Marked != 1 || out.Skipped != 1 || out.Failed != 1 || !strings.Contains(res["observed"].Reason, "channels[]") {
		t.Fatalf("%+v", out)
	}
	if len(e.up.reads) != 1 || e.up.reads[0]["readAt"] != tLate || e.up.reads[0]["channel"] != "console" {
		t.Fatalf("the watermark is read off the conversation's own state, never invented: %+v", e.up.reads)
	}
}

func TestMarkUnreadRewindsJustBeforeTheNewestCountedMessage(t *testing.T) {
	e := compose(t, answered("a", tLate), joined("nothing"))
	out := e.batch("/api/conversations/unread", `{"names":["a","nothing"]}`)
	if out.Marked != 1 || out.Skipped != 1 || !strings.Contains(outcomesOf(out)["nothing"].Reason, "nothing on this console thread") {
		t.Fatalf("%+v", out)
	}
	if len(e.up.reads) != 1 || e.up.reads[0]["rewind"] != true || e.up.reads[0]["readAt"] != "2026-08-13T10:59:59.999999999Z" {
		t.Fatalf("a rewind to just before the newest message: %+v", e.up.reads)
	}
	// with no salt there is no per-person mark to rewind, and the channel-wide one must not be
	t.Setenv("AGENTOPS_CRED_CONSOLE_readerSalt", "")
	e.post("/api/conversations/unread", `{"names":["a"]}`, http.StatusConflict)
}

func TestMarkingReadFoldsAFailedSubmissionIntoEveryResult(t *testing.T) {
	e := compose(t, answered("a", ""), answered("b", ""))
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "")
	out := e.batch("/api/conversations/read", `{"names":["a","b"]}`)
	if out.Failed != 2 || !strings.Contains(out.Results[0].Reason, "command credential") {
		t.Fatalf("%+v", out)
	}
}
