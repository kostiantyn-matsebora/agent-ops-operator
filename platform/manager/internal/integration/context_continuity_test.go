package integration

import (
	"context"
	"encoding/json"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/httpapi"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

// The handle is what carries a conversation's context between runs, and it used
// to be written ONCE. That was unsound: a run may legitimately end in a
// different context than it was asked to continue, and keeping the first handle
// then named something that no longer existed — so every later message repeated
// the same failed continuation. One recoverable loss became permanent.

func loadConversation(t *testing.T, name string) *agentopsv1alpha1.Conversation {
	t.Helper()
	var c agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

// reportRun completes a run, reporting the context handle under the CURRENT
// name. convo is the conversation's display Name — reportRun resolves its
// own CONVO_ID, same as a real runtime would from its own environment.
func reportRun(t *testing.T, srv *httpapi.Server, convo, runID, contextID string) {
	t.Helper()
	rec := adapterReq(srv, "POST", "/work/done", map[string]any{
		"convo": convoID(t, convo), "runId": runID, "status": "succeeded", "result": "ok",
		"runtimeContextId": contextID,
	}, testMasterToken)
	if rec.Code != 200 {
		t.Fatalf("work done: %d %s", rec.Code, rec.Body.String())
	}
}

func contextConv(t *testing.T, name, profile string) *agentopsv1alpha1.Conversation {
	t.Helper()
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = name, ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: profile}
	if err := k8sClient.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, conv.Name) })
	return conv
}

// The behaviour this change exists to fix: after a run ends in a different
// context than it was asked to continue, the NEXT message must continue the one
// that now exists — not repeat the failed continuation forever.
func TestAFallbackHandleIsAdoptedSoOneLossStaysOneLoss(t *testing.T) {
	mkProfile(t, "prof-ctx-adopt")
	conv := contextConv(t, "ctx-adopt", "prof-ctx-adopt")
	srv := apiServer()

	reportRun(t, srv, conv.Name, "r-1", "ctx-first")
	if got := loadConversation(t, conv.Name).ContextID(); got != "ctx-first" {
		t.Fatalf("first handle = %q", got)
	}

	// A later run could not continue ctx-first and completed in a new context.
	reportRun(t, srv, conv.Name, "r-2", "ctx-after-loss")

	after := loadConversation(t, conv.Name)
	if got := after.ContextID(); got != "ctx-after-loss" {
		t.Fatalf("the conversation still names a context that no longer exists: %q", got)
	}
	// Write-once was the bug: it would have left ctx-first here forever, so every
	// subsequent message would repeat the same failed continuation.
	if after.Status.RuntimeContextID != "ctx-after-loss" {
		t.Fatalf("handle not recorded under the current field: %+v", after.Status)
	}
}

// A rename that simply moved the field would strand every in-flight handle at
// the moment of upgrade — restarting the context of every conversation at once,
// which is the exact failure this area exists to prevent.
func TestAConversationFromBeforeTheRenameKeepsItsContext(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-ctx-legacy")
	conv := contextConv(t, "ctx-legacy", "prof-ctx-legacy")

	// As an older manager wrote it: only the retired spelling.
	patch := client.MergeFrom(conv.DeepCopy())
	conv.Status.SessionID = "ctx-legacy-handle"
	if err := k8sClient.Status().Patch(ctx, conv, patch); err != nil {
		t.Fatal(err)
	}

	if got := loadConversation(t, conv.Name).ContextID(); got != "ctx-legacy-handle" {
		t.Fatalf("the upgrade lost the handle: %q", got)
	}

	// ...and the next completed run adopts it under the current name, so the
	// fallback can be removed a release later without stranding anything.
	srv := apiServer()
	reportRun(t, srv, conv.Name, "r-1", "ctx-legacy-handle")

	after := loadConversation(t, conv.Name)
	if after.Status.RuntimeContextID != "ctx-legacy-handle" || after.Status.SessionID != "" {
		t.Fatalf("handle not migrated to the current field: %+v", after.Status)
	}
}

// An older RUNTIME still reports the retired name. Dropping its handle would
// restart the conversation's context on every message.
func TestAnOlderRuntimeStillReportingTheRetiredNameIsHonoured(t *testing.T) {
	mkProfile(t, "prof-ctx-oldrt")
	conv := contextConv(t, "ctx-oldrt", "prof-ctx-oldrt")
	srv := apiServer()

	rec := adapterReq(srv, "POST", "/work/done", map[string]any{
		"convo": string(conv.UID), "runId": "r-1", "status": "succeeded", "result": "ok",
		"sessionId": "ctx-from-old-runtime",
	}, testMasterToken)
	if rec.Code != 200 {
		t.Fatalf("work done: %d %s", rec.Code, rec.Body.String())
	}

	if got := loadConversation(t, conv.Name).ContextID(); got != "ctx-from-old-runtime" {
		t.Fatalf("an older runtime's handle was dropped: %q", got)
	}
}

// Continuity is promised only where it is possible. Without it, a conversation
// is single-run BY DECLARATION and answers fresh — it does not fail, because an
// install with no durable context volume is a configuration the operator chose.
func TestNoHandleIsIssuedWhereContextCannotBeCarried(t *testing.T) {
	mkProfile(t, "prof-ctx-ephemeral")
	conv := contextConv(t, "ctx-ephemeral", "prof-ctx-ephemeral")

	srv := apiServer()
	reportRun(t, srv, conv.Name, "r-1", "ctx-established")

	// Same server, but a deployment that provides no context volume: the reference
	// runtime keeps context there, so continuity is impossible here.
	ephemeral := apiServer()
	ephemeral.Runtime = runtimepod.Config{}

	possible := runtimepod.Resolved{Config: ephemeral.Runtime}.ContinuityPossible()
	if possible {
		t.Fatal("a deployment with no context volume must not promise continuity")
	}
	// The handle is still RECORDED — it is the runtime's, and a later deployment
	// with storage could use it. What changes is that it is not handed back.
	if got := loadConversation(t, conv.Name).ContextID(); got != "ctx-established" {
		t.Fatalf("the handle should still be recorded, got %q", got)
	}
}

// A conversation's runtime sees its own context on EVERY turn. A Coordinator
// member's result reaches its parent as a task, not a reply, and a task unit
// used to carry no handle: the runtime then started a fresh context, and its
// report replaced the conversation's real handle with that empty one, so the
// person's next message continued a context holding only the members' results.
func TestAMemberResultContinuesTheConversationsContextNotAFreshOne(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-ctx-member")
	conv := contextConv(t, "ctx-member", "prof-ctx-member")
	srv := apiServer()

	dispatch := func() (handle, runID string) {
		t.Helper()
		rec := adapterReq(srv, "GET", "/work?convo="+convoID(t, conv.Name)+"&consumer=it-consumer&wait=0", nil, "")
		if rec.Code != 200 {
			t.Fatalf("dispatch: %d %s", rec.Code, rec.Body.String())
		}
		var unit struct {
			RunID            string `json:"runId"`
			RuntimeContextID string `json:"runtimeContextId"`
			ResumeSessionID  string `json:"resumeSessionId"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &unit); err != nil {
			t.Fatal(err)
		}
		if unit.RuntimeContextID != unit.ResumeSessionID {
			t.Fatalf("the two spellings of the handle disagree: %+v", unit)
		}
		return unit.RuntimeContextID, unit.RunID
	}
	addInput := func(id string, typ agentopsv1alpha1.InputType, payload string) {
		t.Helper()
		var c agentopsv1alpha1.Conversation
		if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: conv.Name}, &c); err != nil {
			t.Fatal(err)
		}
		item := agentopsv1alpha1.InputItem{ID: id, Type: typ, Payload: payload}
		c.Spec.Inputs = append(c.Spec.Inputs, item) //nolint:staticcheck // fixture seeds the legacy field, release N's own dual-read path (D11)
		if err := k8sClient.Update(ctx, &c); err != nil {
			t.Fatal(err)
		}
		// GET /work now dispatches by claiming "in.conversation" (task 3.1/3.2),
		// never by reading Spec.Inputs — submitted alongside it so dispatch()
		// below actually finds this input.
		//nolint:contextcheck // test helper, no request context of its own — same idiom as postSignal/expectSend
		submitItem(t, srv, conv.Name, item)
	}

	// The person's first message: nothing to continue yet.
	addInput("i-1", agentopsv1alpha1.InputTask, "check the nodes")
	handle, run := dispatch()
	if handle != "" {
		t.Fatalf("a conversation's first unit starts fresh, got handle %q", handle)
	}
	reportRun(t, srv, conv.Name, run, "ctx-chat")

	// A member's result arrives, as a task.
	addInput("i-2", agentopsv1alpha1.InputTask, "the member found nothing wrong")
	handle, run = dispatch()
	if handle != "ctx-chat" {
		t.Fatalf("a member's result must continue the conversation's context, got handle %q", handle)
	}
	reportRun(t, srv, conv.Name, run, handle)

	// A signal's recurrence and the person's reply continue the same context.
	for i, typ := range []agentopsv1alpha1.InputType{agentopsv1alpha1.InputAlert, agentopsv1alpha1.InputJob, agentopsv1alpha1.InputReply} {
		addInput("i-"+string(rune('3'+i)), typ, "{}")
		handle, run = dispatch()
		if handle != "ctx-chat" {
			t.Fatalf("a %s unit must continue the conversation's context, got handle %q", typ, handle)
		}
		reportRun(t, srv, conv.Name, run, handle)
	}
	if got := loadConversation(t, conv.Name).ContextID(); got != "ctx-chat" {
		t.Fatalf("the conversation's handle was replaced: %q", got)
	}
}
