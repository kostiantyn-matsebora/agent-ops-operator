// Tests for the conversation-commands surface (openspec change
// channel-output-only, tasks.md section 2): the fourth credential
// (commandAuth), the required actor, the ported reopen/delete/
// reset-context/read-mark rules and the converted-verb accept-then-process
// shape every single-conversation verb shares with its /channel/*
// predecessor.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversationtask"
)

const cmdTestToken = "command-master-key"

// cmdServer is busServer plus a CommandToken distinct from every other
// credential a cross-surface test also sets — isolation tests need two
// real, different values, never two empty strings happening to compare
// equal.
func cmdServer(t *testing.T, objs ...client.Object) (*Server, client.Client, command.Transport) {
	t.Helper()
	s, c, bus := busServer(t, objs...)
	s.CommandToken = cmdTestToken
	return s, c, bus
}

// cmdReq issues a request against s.Handler() with the command credential.
func cmdReq(s *Server, method, path string, body any) *httptest.ResponseRecorder {
	return tokenReq(s, method, path, cmdTestToken, body)
}

// tokenReq is cmdReq's own body, generalized over the bearer token — the
// cross-credential tests need to present a token OTHER than the command
// one.
func tokenReq(s *Server, method, path, token string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequestWithContext(context.Background(), method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// ---- 2.1: the fourth credential ---------------------------------------

func TestCommandSurfaceUnconfiguredRefusesWith503(t *testing.T) {
	s, _, _ := busServer(t) // no CommandToken set
	rec := tokenReq(s, "POST", "/command/conversations/x/close", "anything", map[string]any{fieldActor: "op-1"})
	if rec.Code != 503 {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
}

func TestCommandSurfaceRefusesEveryOtherCredential(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	s.ControlPlaneToken = "control-plane-key"
	s.StateReadToken = "state-read-key"
	coordinatorToken := chat.DeriveCoordinatorToken(s.AdapterToken, "co-a", "root-1")

	cases := map[string]string{
		"master adapter token": s.AdapterToken,
		"control-plane token":  s.ControlPlaneToken,
		"state-read token":     s.StateReadToken,
		"coordinator token":    coordinatorToken,
	}
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			rec := tokenReq(s, "POST", "/command/conversations/conv-1/close", token, map[string]any{fieldActor: "op-1"})
			if rec.Code != 401 {
				t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCommandTokenOpensNothingElse(t *testing.T) {
	s, _, _ := cmdServer(t)
	s.ControlPlaneToken = "control-plane-key"
	s.StateReadToken = "state-read-key"

	routes := []string{
		"/channel/channels?adapter=slack",
		"/signal/sources",
		"/state/conversations",
		"/control-plane/probes/p1",
	}
	for _, path := range routes {
		t.Run(path, func(t *testing.T) {
			rec := tokenReq(s, "GET", path, cmdTestToken, nil)
			if rec.Code != 401 {
				t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCommandCredentialReachesTheCommandSurface(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), conv)
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/reopen", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
}

func TestCommandUnknownRouteIs404(t *testing.T) {
	s, _, _ := cmdServer(t)
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/frobnicate", map[string]any{fieldActor: "op-1"})
	if rec.Code != 404 {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

// ---- 2.2: actor is required, recorded, never on the Conversation -------

func TestCommandMissingActorIsRefused400(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	routes := []string{
		"/command/conversations/conv-1/close",
		"/command/conversations/conv-1/reopen",
		"/command/conversations/conv-1/delete",
		"/command/conversations/conv-1/reset-context",
	}
	for _, path := range routes {
		t.Run(path, func(t *testing.T) {
			rec := cmdReq(s, "POST", path, map[string]any{})
			if rec.Code != 400 {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCommandOversizedActorIsRefused400(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/close",
		map[string]any{fieldActor: strings.Repeat("a", 257)})
	if rec.Code != 400 {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestCommandActorWithControlCharacterIsRefused400(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/close",
		map[string]any{fieldActor: "op\x00-1"})
	if rec.Code != 400 {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// actorRecordingCase names one single-conversation verb exercised by
// TestCommandActorIsRecordedOnTheTaskNeverOnTheConversation.
type actorRecordingCase struct {
	name string
	path string
	prep func(*agentopsv1alpha1.Conversation)
}

// TestCommandActorIsRecordedOnTheTaskNeverOnTheConversation covers 2.2 for
// each single-conversation verb: the task's own payload carries the actor
// the caller named, and the Conversation object itself — read back through
// the fake client, the same object the manager's own write path patches —
// carries that string NOWHERE.
func TestCommandActorIsRecordedOnTheTaskNeverOnTheConversation(t *testing.T) {
	const actor = "operator-99"
	cases := []actorRecordingCase{
		{"close", "close", func(c *agentopsv1alpha1.Conversation) {}},
		{"reopen", "reopen", func(c *agentopsv1alpha1.Conversation) { c.Status.Phase = agentopsv1alpha1.ConversationClosed }},
		{"delete", "delete", func(c *agentopsv1alpha1.Conversation) { c.Status.Phase = agentopsv1alpha1.ConversationClosed }},
		{"reset-context", "reset-context", func(c *agentopsv1alpha1.Conversation) { c.Status.RuntimeContextID = "ctx-1" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { testCommandActorRecording(t, tc, actor) })
	}
}

// testCommandActorRecording runs one actorRecordingCase: the request's actor
// must reach the task payload and never the Conversation object.
func testCommandActorRecording(t *testing.T, tc actorRecordingCase, actor string) {
	t.Helper()
	conv := convTestBoundConv("conv-1", "c1", "t1")
	tc.prep(conv)
	s, c, bus := cmdServer(t, convTestChannel("c1", "slack"), conv)

	rec := cmdReq(s, "POST", "/command/conversations/conv-1/"+tc.path, map[string]any{fieldActor: actor})
	if rec.Code != 202 {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	ids := acceptedIDs(t, rec)
	if len(ids) == 0 {
		t.Fatal("want at least one taskId")
	}
	task, err := bus.GetTask(context.Background(), ids[len(ids)-1])
	if err != nil {
		t.Fatal(err)
	}
	p, err := conversationtask.Decode(task.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if p.Actor != actor {
		t.Fatalf("task payload actor = %q, want %q", p.Actor, actor)
	}

	drainAllConvTasks(t, s, bus, ids)
	var got agentopsv1alpha1.Conversation
	err = c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got)
	if tc.name == "delete" {
		// Deleted outright: there is no Conversation object left to
		// carry the actor, trivially satisfying the rule.
		if err == nil {
			t.Fatal("want conv-1 gone once the delete is processed")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), actor) {
		t.Fatalf("the Conversation record must never carry the actor, found %q in: %s", actor, raw)
	}
}

// ---- 2.3: ported reopen/delete/reset-context/read-mark rules -----------

func TestCommandReopenAcceptsThenReopens(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-1"}
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Name, profile.Namespace = "prof-1", "agent-ops"
	s, c, bus := cmdServer(t, convTestChannel("c1", "slack"), conv, profile)

	rec := cmdReq(s, "POST", "/command/conversations/conv-1/reopen", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	ids := acceptedIDs(t, rec)

	// Accepted, not yet performed.
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("accept must not perform the work: want still Closed, got %s", got.Status.Phase)
	}

	drainAllConvTasks(t, s, bus, ids)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationIdle {
		t.Fatalf("once processed, want Idle, got %s", got.Status.Phase)
	}
}

// A Closed conversation is still a live match (conversation-identity
// Decision 5: "A Closed conversation is live") — reopen is the one verb
// whose whole job is to act on exactly that state, so a typed name landing
// on one must resolve, never 404 as if the name were absent. Ported from
// the retired /channel/* route's own TestHandleConversationReopenOnA
// ClosedMatchResolvesRatherThanNotFound — commandConversation's Live()
// check carries the same rule.
func TestCommandReopenOnAClosedMatchResolvesRatherThanNotFound(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), conv)
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/reopen", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("a Closed match must resolve and accept, got %d: %s", rec.Code, rec.Body.String())
	}
}

// A conversation a finalizer is still holding (DeletionTimestamp set) is
// NOT a live match (Decision 5) — reopening it would fight a delete already
// in flight, so the typed name must answer exactly as an absent one does.
// Ported from the retired /channel/* route's own
// TestHandleConversationReopenOnADeletionMarkedConversationIsRefusedAsUnknown.
func TestCommandReopenOnADeletionMarkedConversationIsRefusedAsUnknown(t *testing.T) {
	conv := markDeleting(convTestBoundConv("conv-1", "c1", "t1"))
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), conv)
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/reopen", map[string]any{fieldActor: "op-1"})
	if rec.Code != 404 {
		t.Fatalf("a deletion-marked record must be treated as unknown, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCommandCloseAcceptsThenCloses(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	s, c, bus := cmdServer(t, convTestChannel("c1", "slack"), conv)

	rec := cmdReq(s, "POST", "/command/conversations/conv-1/close", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	ids := acceptedIDs(t, rec)

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("accept must not perform the work: want not yet Closed")
	}

	drainAllConvTasks(t, s, bus, ids)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("once processed, want Closed, got %s", got.Status.Phase)
	}
}

func TestCommandCloseOfAClosedConversationIsRefused409(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), conv)
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/close", map[string]any{fieldActor: "op-1"})
	if rec.Code != 409 {
		t.Fatalf("want 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if ids := acceptedIDs(t, rec); len(ids) != 0 {
		t.Fatalf("a refused close must enqueue nothing, got %v", ids)
	}
}

// A close issued after an intervening reopen must not collide with the
// dedup window of the FIRST close's CommandID — conv.ID is stable across a
// reopen (same life, terminology.md), so the id must carry conv.Reopens too,
// exactly as internal/chat/ops.go already does for its own op ids. Without
// it, commandbus answers the second close with the first close's
// already-succeeded task and never runs the handler again.
func TestCommandCloseAfterReopenRunsAgainRatherThanDeduping(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-1"}
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Name, profile.Namespace = "prof-1", "agent-ops"
	s, c, bus := cmdServer(t, convTestChannel("c1", "slack"), conv, profile)
	ctx := context.Background()
	key := types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}

	rec := cmdReq(s, "POST", "/command/conversations/conv-1/close", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("first close: want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	drainAllConvTasks(t, s, bus, acceptedIDs(t, rec))
	var got agentopsv1alpha1.Conversation
	if err := c.Get(ctx, key, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("first close: want Closed, got %s", got.Status.Phase)
	}

	rec = cmdReq(s, "POST", "/command/conversations/conv-1/reopen", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("reopen: want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	drainAllConvTasks(t, s, bus, acceptedIDs(t, rec))
	if err := c.Get(ctx, key, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationIdle {
		t.Fatalf("reopen: want Idle, got %s", got.Status.Phase)
	}
	if got.Status.Reopens != 1 {
		t.Fatalf("reopen: want Reopens=1, got %d", got.Status.Reopens)
	}

	rec = cmdReq(s, "POST", "/command/conversations/conv-1/close", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("second close: want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	ids := acceptedIDs(t, rec)
	if len(ids) == 0 {
		t.Fatal("second close: must enqueue a task, not dedupe against the first close's CommandID")
	}
	drainAllConvTasks(t, s, bus, ids)
	if err := c.Get(ctx, key, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("second close: want Closed, got %s (dedup against the first close's CommandID would strand it Idle)", got.Status.Phase)
	}
}

func TestCommandDeleteRefusesANotYetClosedConversationImmediately(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/delete", map[string]any{fieldActor: "op-1"})
	if rec.Code != 409 {
		t.Fatalf("want 409 for a conversation that is not Closed, got %d: %s", rec.Code, rec.Body.String())
	}
}

// A target already on its way out under a finalizer is the outcome delete
// wanted, same idempotent success as a genuinely absent name. Ported from
// the retired /channel/* route's own
// TestHandleConversationDeleteOfADeletionMarkedConversationSucceedsWithNoTask.
func TestCommandDeleteOfADeletionMarkedConversationSucceedsWithNoTask(t *testing.T) {
	conv := markDeleting(convTestBoundConv("conv-1", "c1", "t1"))
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), conv)
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/delete", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("a target already on its way out is the outcome delete wanted, got %d: %s", rec.Code, rec.Body.String())
	}
	ids := acceptedIDs(t, rec)
	if len(ids) != 0 {
		t.Fatalf("nothing to do means no task, got %v", ids)
	}
}

func TestCommandDeleteOfAnAbsentConversationSucceedsWithNoTask(t *testing.T) {
	s, _, _ := cmdServer(t)
	rec := cmdReq(s, "POST", "/command/conversations/never-existed/delete", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("want 202 for an already-absent conversation, got %d: %s", rec.Code, rec.Body.String())
	}
	if ids := acceptedIDs(t, rec); len(ids) != 0 {
		t.Fatalf("nothing to do means no task, got %v", ids)
	}
}

func TestCommandDeleteAcceptsThenRemoves(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, c, bus := cmdServer(t, convTestChannel("c1", "slack"), conv)

	rec := cmdReq(s, "POST", "/command/conversations/conv-1/delete", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	ids := acceptedIDs(t, rec)
	drainAllConvTasks(t, s, bus, ids)

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err == nil {
		t.Fatal("conv-1 must be gone once the delete is processed")
	}
}

func TestCommandResetContextAcceptsThenClearsAndAnnounces(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Status.RuntimeContextID = "ctx-123"
	s, c, bus := cmdServer(t, convTestChannel("c1", "slack"), conv)

	rec := cmdReq(s, "POST", "/command/conversations/conv-1/reset-context", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	ids := acceptedIDs(t, rec)
	drainAllConvTasks(t, s, bus, ids)

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.RuntimeContextID != "" {
		t.Fatalf("want the handle cleared once processed, got %q", got.Status.RuntimeContextID)
	}
	if claimOp(s.Ops, "slack") == nil {
		t.Fatal("want the reset announced once processed")
	}
}

// TestCommandConversationIDStaleIsRefused409 covers the optional
// conversationId precondition (design D-b/2.3): a caller naming the id it
// last saw, now stale, is refused rather than acting on a different life
// of the same name.
func TestCommandConversationIDStaleIsRefused409(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), conv)
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/close",
		map[string]any{fieldActor: "op-1", "conversationId": "not-the-current-id"})
	if rec.Code != 409 {
		t.Fatalf("want 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if ids := acceptedIDs(t, rec); len(ids) != 0 {
		t.Fatalf("a stale conversationId must enqueue nothing, got %v", ids)
	}
}

// TestCommandConversationIDMatchingSucceeds is the same precondition's
// other side: the id the caller names is simply what busServer's assignUIDs
// already put there (the conversation's own Name, absent an explicit UID),
// so naming it correctly must not be refused.
func TestCommandConversationIDMatchingSucceeds(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), conv)
	rec := cmdReq(s, "POST", "/command/conversations/conv-1/close",
		map[string]any{fieldActor: "op-1", "conversationId": "conv-1"})
	if rec.Code != 202 {
		t.Fatalf("want 202, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCommandReadMarksByConversationAndChannel(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	rec := cmdReq(s, "POST", "/command/conversations/read", map[string]any{
		"actor": "op-1",
		"reads": []map[string]any{
			{"conversation": "conv-1", "channel": "c1", "readAt": "2026-08-13T10:12:04Z"},
		},
	})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Marked, Skipped, Failed int
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Marked != 1 || out.Failed != 0 {
		t.Fatalf("want marked=1 failed=0, got %+v: %s", out, rec.Body.String())
	}
}

func TestCommandReadChannelWithNoThreadFailsItsEntry(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	rec := cmdReq(s, "POST", "/command/conversations/read", map[string]any{
		"actor": "op-1",
		"reads": []map[string]any{
			{"conversation": "conv-1", "channel": "no-such-channel", "readAt": "2026-08-13T10:12:04Z"},
		},
	})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Failed int
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Failed != 1 {
		t.Fatalf("want failed=1, got %+v: %s", out, rec.Body.String())
	}
}

func TestCommandReadMissingActorIsRefused400(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	rec := cmdReq(s, "POST", "/command/conversations/read", map[string]any{
		"reads": []map[string]any{
			{"conversation": "conv-1", "channel": "c1", "readAt": "2026-08-13T10:12:04Z"},
		},
	})
	if rec.Code != 400 {
		t.Fatalf("want 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCommandReadOversizedBatchIsRefused400(t *testing.T) {
	s, _, _ := cmdServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	reads := make([]map[string]any, MaxReadBatch+1)
	for i := range reads {
		reads[i] = map[string]any{fieldConversation: "conv-1", "channel": "c1", "readAt": "2026-08-13T10:12:04Z"}
	}
	rec := cmdReq(s, "POST", "/command/conversations/read", map[string]any{fieldActor: "op-1", "reads": reads})
	if rec.Code != 400 {
		t.Fatalf("want 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

// ---- 2.4: every single-conversation verb is a converted verb -----------

// TestCommandAcceptPrecedesWork is the bus-backed test the task asks for: a
// close's 202 carries a task id, and the conversation is observably
// unperformed until that task is claimed and handled — the reply precedes
// the work, never the other way around.
func TestCommandAcceptPrecedesWork(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	s, c, bus := cmdServer(t, convTestChannel("c1", "slack"), conv)

	rec := cmdReq(s, "POST", "/command/conversations/conv-1/close", map[string]any{fieldActor: "op-1"})
	if rec.Code != 202 {
		t.Fatalf("want 202, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		InvocationID string   `json:"invocationId"`
		TaskIDs      []string `json:"taskIds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.InvocationID == "" || len(out.TaskIDs) == 0 {
		t.Fatalf("want an invocationId and at least one taskId, got %+v", out)
	}

	task, err := bus.GetTask(context.Background(), out.TaskIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if task.State != command.StateQueued {
		t.Fatalf("want the task still queued right after accept, got %s", task.State)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("the reply must precede the work: conv-1 must not be Closed yet")
	}

	drainAllConvTasks(t, s, bus, out.TaskIDs)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatalf("Get conv-1: %v", err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("once the task is handled, want Closed, got %s", got.Status.Phase)
	}
}
