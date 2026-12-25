package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// erroringReader always fails to read, for exercising readJSON's error path —
// an httptest body backed by a string or bytes.Reader never errors, so this is
// the only way to reach it.
type erroringReader struct{}

func (erroringReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

const coordTestMasterKey = "master-key"

// coordServer builds a Server wired for /coordinate/*: a fake client seeded
// with the given objects, a Router sharing the same client, the master key
// every derived token in these tests is checked against, and a fresh
// commandbus/memory Transport — close and escalate (async-command-bus task 5.2/
// 5.5) accept onto it now; invoke and read stay fully synchronous (D-12)
// and never touch it.
func coordServer(t *testing.T, objs ...client.Object) (*Server, client.Client) {
	t.Helper()
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(objs...).Build()
	store, runs, blobs := testConversations(t, c, "agent-ops"), testRuns(t, c, "agent-ops"), testBlobs(c, "agent-ops")
	bus := memory.Open()
	// async-command-bus task 6: shares the SAME Transport as the Server below.
	q := &channelshandler.OpQueue{Conversations: store, Runs: runs, Registry: channelshandler.NewRegistry(), Transport: bus}
	router := &chat.Router{Client: c, Reader: c, Conversations: store, Runs: runs, Blobs: blobs, Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Ops: q}
	return &Server{
		Reader: c, Client: c, Conversations: store, Runs: runs, Blobs: blobs, Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"},
		AdapterToken: coordTestMasterKey, Router: router, Transport: bus,
	}, c
}

// drainCoordinateTasks runs every taskId a /coordinate/close or
// /coordinate/escalate accept returned to a terminal state, against s's own
// Transport — coordinate_test.go's own use of the SAME drainAllConvTasks
// acceptendpoints_test.go defines, since both live in package httpapi.
func drainCoordinateTasks(t *testing.T, s *Server, rec *httptest.ResponseRecorder) {
	t.Helper()
	var out struct {
		TaskIDs []string `json:"taskIds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	drainAllConvTasks(t, s, s.Transport, out.TaskIDs)
}

func postCoordinate(s *Server, path, token string, body map[string]any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", path, strings.NewReader(string(raw)))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func coordCoordinator(name string, agents ...agentopsv1alpha1.CoordinatorAgentEntry) *agentopsv1alpha1.Coordinator {
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = name, "agent-ops"
	co.Spec.Agents = agents
	return co
}

func coordRoot(name, coordinator string) *agentopsv1alpha1.Conversation {
	c := &agentopsv1alpha1.Conversation{}
	c.Name, c.Namespace = name, "agent-ops"
	c.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: coordinator}
	return c
}

func TestHandleCoordinateInvokeRefusesTheWrongToken(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	rec := postCoordinate(s, "/coordinate/invoke", "not-the-right-token",
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "do it"})
	if rec.Code != 401 {
		t.Fatalf("want 401, got %d: %s", rec.Code, rec.Body.String())
	}
}

// callerActingForCoordinator excludes a deletion-marked caller exactly as
// callerConversation does (design conversation-identity, Decision 5): a
// finalizer is still holding it, so it is not a live match and the token
// check never even runs — it fails identically to an unknown conversation.
func TestHandleCoordinateInvokeRefusesADeletionMarkedCaller(t *testing.T) {
	root := markDeleting(coordRoot("root-1", "co-a"))
	s, _ := coordServer(t, coordCoordinator("co-a"), root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "do it"})
	if rec.Code != 401 {
		t.Fatalf("a deletion-marked caller must be refused like an unknown one, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateInvokeSucceedsWithTheDerivedToken(t *testing.T) {
	capability := &agentopsv1alpha1.AgentCapability{}
	capability.Name, capability.Namespace = "cap-worker", "agent-ops"
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Name, profile.Namespace = "profile-worker", "agent-ops"
	capability.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profile.Name}
	co := coordCoordinator("co-a", agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does it", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	})
	root := coordRoot("root-1", "co-a")
	s, c := coordServer(t, co, root, capability, profile)

	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")
	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "do it"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["status"] != "created" || out["member"] == "" {
		t.Fatalf("want a created member, got %+v", out)
	}
	var member agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: out["member"]}, &member); err != nil {
		t.Fatal(err)
	}
	if member.Spec.CausedBy == nil || member.Spec.CausedBy.Parent != "root-1" {
		t.Fatalf("the created member must be caused by the caller, got %+v", member.Spec.CausedBy)
	}
}

func TestHandleCoordinateCloseEnforcesOneHopReach(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	grandchild := &agentopsv1alpha1.Conversation{}
	grandchild.Name, grandchild.Namespace = "grandchild-1", "agent-ops"
	grandchild.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "member-1", Entry: "helper"}
	s, c := coordServer(t, coordCoordinator("co-a"), root, member, grandchild)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	// The direct member: allowed. Accept stays 200, but the close is now
	// deferred into taskCloseCoordinated — the conversation is still open
	// right after the 202-shaped... 200 reply, exactly as every other
	// converted endpoint's own accept-then-process split (design D-9).
	rec := postCoordinate(s, "/coordinate/close", token,
		map[string]any{fieldConversation: "root-1", "target": "member-1", "reason": "done"})
	if rec.Code != 200 {
		t.Fatalf("closing a direct member must succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	drainCoordinateTasks(t, s, rec)
	var gotMember agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "member-1"}, &gotMember)
	if gotMember.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatal("the direct member must be closed once its task is processed")
	}

	// The grandchild, reached directly from the root: refused. Accept still
	// returns 200 (the widened-scope check is no longer a cheap read run at
	// accept — it runs, unchanged, inside taskCloseCoordinated), but once
	// drained the conversation is untouched.
	root2 := coordRoot("root-2", "co-a")
	memberOf2 := &agentopsv1alpha1.Conversation{}
	memberOf2.Name, memberOf2.Namespace = "member-2", "agent-ops"
	memberOf2.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-2", Entry: "worker"}
	grandOf2 := &agentopsv1alpha1.Conversation{}
	grandOf2.Name, grandOf2.Namespace = "grandchild-2", "agent-ops"
	grandOf2.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "member-2", Entry: "helper"}
	s2, c2 := coordServer(t, coordCoordinator("co-a"), root2, memberOf2, grandOf2)
	token2 := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-2")
	rec2 := postCoordinate(s2, "/coordinate/close", token2,
		map[string]any{fieldConversation: "root-2", "target": "grandchild-2", "reason": "trying to reach too far"})
	if rec2.Code != 200 {
		t.Fatalf("accept must succeed even for an eventually out-of-scope close, got %d: %s", rec2.Code, rec2.Body.String())
	}
	drainCoordinateTasks(t, s2, rec2)
	var gotGrand agentopsv1alpha1.Conversation
	c2.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "grandchild-2"}, &gotGrand)
	if gotGrand.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("an out-of-scope close must change nothing once its task is processed")
	}
}

// coordinator-unconditional-channels: the root's channel is already bound at
// creation, exactly as a Pipeline's own is, so `escalate` stamps the digest
// and leaves ChannelRefs exactly as it found it — it posts into an
// already-open thread rather than opening one.
func TestHandleCoordinateEscalatePostsIntoTheAlreadyBoundThreadOnTheUncausedRoot(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	root.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "ops-desk"}}
	root.Spec.EscalationChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "ops-desk"}}
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = "ops-desk", "agent-ops"
	ch.Spec.Adapter = "telegram"
	s, c := coordServer(t, coordCoordinator("co-a"), root, ch)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/escalate", token,
		map[string]any{fieldConversation: "root-1", "message": "3 members failed"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	drainCoordinateTasks(t, s, rec)
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &got)
	if got.Status.EscalatedAt == nil || got.Status.EscalationMessage != "3 members failed" {
		t.Fatalf("escalate must stamp the digest, got %+v", got.Status)
	}
	if len(got.Spec.ChannelRefs) != 1 || got.Spec.ChannelRefs[0].Name != "ops-desk" {
		t.Fatalf("escalate must leave the already-bound channel exactly as it was, got %v", got.Spec.ChannelRefs)
	}
}

func TestHandleCoordinateReadChannelReaderProjection(t *testing.T) {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = "voice-desk", "agent-ops"
	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "conv-1", "agent-ops"
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "voice-desk"}}
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "voice-desk", ThreadID: "t1"}}
	conv.Status.Brief = "discussing the outage"
	other := &agentopsv1alpha1.Conversation{}
	other.Name, other.Namespace = "conv-2", "agent-ops"
	s, _ := coordServer(t, ch, conv, other)

	token := channelsdomain.DeriveChannelReaderToken(coordTestMasterKey, "voice-desk")
	rec := postCoordinate(s, "/coordinate/read", token, map[string]any{fieldChannel: "voice-desk"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Conversations []conversationProjection `json:"conversations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Conversations) != 1 || out.Conversations[0].Name != "conv-1" || out.Conversations[0].Brief != "discussing the outage" {
		t.Fatalf("must list only conversations with a thread on this channel, got %+v", out.Conversations)
	}
}

func TestHandleCoordinateReadRefusesOutOfScope(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	unrelated := &agentopsv1alpha1.Conversation{}
	unrelated.Name, unrelated.Namespace = "unrelated-1", "agent-ops"
	s, _ := coordServer(t, coordCoordinator("co-a"), root, unrelated)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/read", token,
		map[string]any{fieldConversation: "root-1", "target": "unrelated-1"})
	if rec.Code != 403 {
		t.Fatalf("reading outside the caller's own subtree must be refused, got %d: %s", rec.Code, rec.Body.String())
	}
}

// A Closed member is still a live match (Decision 5) — read must project
// it, never answer as if the name resolved to nothing.
func TestHandleCoordinateReadReachesAClosedMember(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	member.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, _ := coordServer(t, coordCoordinator("co-a"), root, member)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/read", token,
		map[string]any{fieldConversation: "root-1", "target": "member-1"})
	if rec.Code != 200 {
		t.Fatalf("a Closed match must resolve, got %d: %s", rec.Code, rec.Body.String())
	}
}

// A target a finalizer is still holding is not a live match (Decision 5) —
// read of it answers exactly as a name naming nothing would, never a
// projection of a record already on its way out.
func TestHandleCoordinateReadRefusesADeletionMarkedTarget(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	member := markDeleting(&agentopsv1alpha1.Conversation{})
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	s, _ := coordServer(t, coordCoordinator("co-a"), root, member)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/read", token,
		map[string]any{fieldConversation: "root-1", "target": "member-1"})
	if rec.Code != 404 {
		t.Fatalf("a deletion-marked target must be treated as unknown, got %d: %s", rec.Code, rec.Body.String())
	}
}

// descendsFrom walks UP the causedBy chain, so a target more than one hop
// below the caller must still resolve — the loop's "fetch the parent and
// keep walking" branch, which a direct member or an unrelated conversation
// (both one comparison away from an answer) never exercises.
func TestHandleCoordinateReadReachesADescendantAtAnyDepth(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	grandchild := &agentopsv1alpha1.Conversation{}
	grandchild.Name, grandchild.Namespace = "grandchild-1", "agent-ops"
	grandchild.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "member-1", Entry: "helper"}
	s, _ := coordServer(t, coordCoordinator("co-a"), root, member, grandchild)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/read", token,
		map[string]any{fieldConversation: "root-1", "target": "member-1"})
	if rec.Code != 200 {
		t.Fatalf("a direct member is in scope, got %d: %s", rec.Code, rec.Body.String())
	}

	rec2 := postCoordinate(s, "/coordinate/read", token,
		map[string]any{fieldConversation: "root-1", "target": "grandchild-1"})
	if rec2.Code != 200 {
		t.Fatalf("the caller's own subtree reaches any depth, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var out conversationProjection
	if err := json.Unmarshal(rec2.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Name != "grandchild-1" {
		t.Fatalf("want the grandchild's own projection, got %+v", out)
	}
}

// listFailsConversations is a Conversations store whose List always fails,
// isolating descendsFrom's own loop (which resolves CausedBy.Parent by
// state.ByID) from the Get calls authentication and target resolution make.
type listFailsConversations struct {
	state.Collection[state.ConversationRecord]
	// okID is the one ID whose List still succeeds: the caller's own, which
	// authentication resolves by ID before the ancestry walk begins.
	okID string
}

var errAncestryUnreadable = errors.New("ancestry unreadable")

func (l listFailsConversations) List(ctx context.Context, idx state.Index[state.ConversationRecord], v string) ([]state.ConversationRecord, error) {
	if v == l.okID {
		return l.Collection.List(ctx, idx, v)
	}
	return nil, errAncestryUnreadable
}

// descendsFrom walks up by state.ByID, one List per hop beyond the first
// comparison — a read failure resolving an ancestor must fail the read
// outright (500), never be mistaken for "out of scope" or "no such parent".
func TestHandleCoordinateReadReturns500WhenTheAncestryCannotBeRead(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	grandchild := &agentopsv1alpha1.Conversation{}
	grandchild.Name, grandchild.Namespace = "grandchild-1", "agent-ops"
	grandchild.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "member-1", Entry: "helper"}
	s, _ := coordServer(t, coordCoordinator("co-a"), root, member, grandchild)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")
	s.Conversations = listFailsConversations{Collection: s.Conversations, okID: "root-1"}

	rec := postCoordinate(s, "/coordinate/read", token,
		map[string]any{fieldConversation: "root-1", "target": "grandchild-1"})
	if rec.Code != 500 {
		t.Fatalf("an unreadable ancestry must fail the read, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestReadJSONPropagatesAReadError(t *testing.T) {
	req := httptest.NewRequest("POST", "/coordinate/invoke", erroringReader{})
	var v map[string]any
	if err := readJSON(req, &v); err == nil {
		t.Fatal("want an error when the body cannot be read")
	}
}

func TestStatusForMapsAParallelismRefusalToARetryable409(t *testing.T) {
	err := fmt.Errorf("%w (3 working, limit 3)", chat.ErrMaxParallelMembers)
	if got := statusFor(err); got != 409 {
		t.Fatalf("want 409 so a caller can tell it from a closing refusal, got %d", got)
	}
}

func TestStatusForDefaultsTo500ForAnUnrecognizedError(t *testing.T) {
	if got := statusFor(errors.New("something unexpected")); got != 500 {
		t.Fatalf("want 500 for an unrecognized error, got %d", got)
	}
}

func TestCallerConversationRefusesEmptyInputs(t *testing.T) {
	s, _ := coordServer(t)
	if _, err := s.callerConversation(context.Background(), "", "sometoken"); err != errWrongToken {
		t.Fatalf("want errWrongToken for an empty name, got %v", err)
	}
	if _, err := s.callerConversation(context.Background(), "root-1", ""); err != errWrongToken {
		t.Fatalf("want errWrongToken for an empty token, got %v", err)
	}
}

func TestCallerConversationRefusesAnUnknownConversation(t *testing.T) {
	s, _ := coordServer(t)
	if _, err := s.callerConversation(context.Background(), "does-not-exist", "sometoken"); err != errWrongToken {
		t.Fatalf("want errWrongToken for an unknown conversation, got %v", err)
	}
}

func TestCallerConversationRefusesANonCoordinatorConversation(t *testing.T) {
	plain := &agentopsv1alpha1.Conversation{}
	plain.Name, plain.Namespace = "plain-1", "agent-ops"
	s, _ := coordServer(t, plain)
	if _, err := s.callerConversation(context.Background(), "plain-1", "sometoken"); err != errWrongToken {
		t.Fatalf("want errWrongToken for a conversation with no coordinatorRef, got %v", err)
	}
}

func TestCallerChannelRefusesEmptyInputs(t *testing.T) {
	s, _ := coordServer(t)
	if _, err := s.callerChannel(context.Background(), "", "sometoken"); err != errWrongToken {
		t.Fatalf("want errWrongToken for an empty name, got %v", err)
	}
}

func TestCallerChannelRefusesAnUnknownChannel(t *testing.T) {
	s, _ := coordServer(t)
	if _, err := s.callerChannel(context.Background(), "does-not-exist", "sometoken"); err != errWrongToken {
		t.Fatalf("want errWrongToken for an unknown channel, got %v", err)
	}
}

func TestCallerChannelRefusesAWrongToken(t *testing.T) {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = "voice-desk", "agent-ops"
	s, _ := coordServer(t, ch)
	if _, err := s.callerChannel(context.Background(), "voice-desk", "wrong"); err != errWrongToken {
		t.Fatalf("want errWrongToken for a wrong token, got %v", err)
	}
}

func TestHandleCoordinateInvokeRejectsMissingFields(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")
	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker"})
	if rec.Code != 400 {
		t.Fatalf("want 400 for a missing task, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateInvokePropagatesAnUnknownAgentRefusal(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")
	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "nope", "task": "do it"})
	if rec.Code != 403 {
		t.Fatalf("want 403 for an unknown agents[] entry, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateInvokeReports500ForAnUnrecognizedRouterError(t *testing.T) {
	root := coordRoot("root-1", "co-missing") // names a Coordinator that does not exist
	s, _ := coordServer(t, root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-missing", "root-1")
	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "do it"})
	if rec.Code != 500 {
		t.Fatalf("want 500 for an unrecognized router error, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateInvokeReportsAttachedOnReuse(t *testing.T) {
	capability := &agentopsv1alpha1.AgentCapability{}
	capability.Name, capability.Namespace = "cap-worker", "agent-ops"
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Name, profile.Namespace = "profile-worker", "agent-ops"
	capability.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profile.Name}
	co := coordCoordinator("co-a", agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does it", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	})
	root := coordRoot("root-1", "co-a")
	s, _ := coordServer(t, co, root, capability, profile)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	first := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "first"})
	if first.Code != 200 {
		t.Fatalf("first invoke: want 200, got %d: %s", first.Code, first.Body.String())
	}
	second := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "second"})
	if second.Code != 200 {
		t.Fatalf("second invoke: want 200, got %d: %s", second.Code, second.Body.String())
	}
	var out map[string]string
	if err := json.Unmarshal(second.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["status"] != "attached" {
		t.Fatalf("a second invoke of the same entry must attach, got %+v", out)
	}
}

func TestHandleCoordinateCloseRejectsMissingReason(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")
	rec := postCoordinate(s, "/coordinate/close", token, map[string]any{fieldConversation: "root-1"})
	if rec.Code != 400 {
		t.Fatalf("want 400 for a missing reason, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateCloseRefusesAWrongToken(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	rec := postCoordinate(s, "/coordinate/close", "wrong-token",
		map[string]any{fieldConversation: "root-1", "reason": "done"})
	if rec.Code != 401 {
		t.Fatalf("want 401 for a wrong token, got %d: %s", rec.Code, rec.Body.String())
	}
}

// A Closed direct member is still a live match (Decision 5) — close must
// resolve it, same as any other target, even though the verb itself then
// has nothing further to do.
func TestHandleCoordinateCloseOfAClosedMemberStillResolves(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	member.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, _ := coordServer(t, coordCoordinator("co-a"), root, member)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/close", token,
		map[string]any{fieldConversation: "root-1", "target": "member-1", "reason": "already done"})
	if rec.Code != 200 {
		t.Fatalf("a Closed match must resolve and accept, got %d: %s", rec.Code, rec.Body.String())
	}
	drainCoordinateTasks(t, s, rec)
}

// A target a finalizer is still holding is not a live match (Decision 5) —
// already departing, so a close on it is a no-op once the task runs, the
// same outcome a target already fully gone gets.
func TestHandleCoordinateCloseOfADeletionMarkedTargetIsANoOpOnceProcessed(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	member := markDeleting(&agentopsv1alpha1.Conversation{})
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	s, c := coordServer(t, coordCoordinator("co-a"), root, member)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/close", token,
		map[string]any{fieldConversation: "root-1", "target": "member-1", "reason": "done"})
	if rec.Code != 200 {
		t.Fatalf("accept must still succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	drainCoordinateTasks(t, s, rec)
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "member-1"}, &got)
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("a deletion-marked target must not be stamped Closed by a close racing its own delete")
	}
}

func TestHandleCoordinateCloseDefaultsTargetToTheCaller(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	root.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	s, c := coordServer(t, coordCoordinator("co-a"), root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/close", token, map[string]any{fieldConversation: "root-1", "reason": "done"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	drainCoordinateTasks(t, s, rec)
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &got)
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatal("omitting target must close the caller itself, once its task is processed")
	}
}

// A Closed caller is still a live match (Decision 5) — escalate carries no
// phase check of its own (Router.Escalate), so the accept step must resolve
// it rather than answer as if the name were absent.
func TestHandleCoordinateEscalateOnAClosedCallerStillResolves(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	root.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, c := coordServer(t, coordCoordinator("co-a"), root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/escalate", token, map[string]any{fieldConversation: "root-1", "message": "still here"})
	if rec.Code != 200 {
		t.Fatalf("a Closed match must resolve and accept, got %d: %s", rec.Code, rec.Body.String())
	}
	drainCoordinateTasks(t, s, rec)
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &got)
	if got.Status.EscalatedAt == nil {
		t.Fatal("once processed, the escalate must have run")
	}
}

// A caller a finalizer is still holding is not a live match (Decision 5) —
// the bearer token cannot be re-derived against a name that no longer
// resolves, so it fails identically to a wrong token.
func TestHandleCoordinateEscalateRefusesADeletionMarkedCaller(t *testing.T) {
	root := markDeleting(coordRoot("root-1", "co-a"))
	s, _ := coordServer(t, coordCoordinator("co-a"), root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/escalate", token, map[string]any{fieldConversation: "root-1", "message": "help"})
	if rec.Code != 401 {
		t.Fatalf("want 401, a deletion-marked caller must not resolve, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateEscalateRejectsMissingMessage(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")
	rec := postCoordinate(s, "/coordinate/escalate", token, map[string]any{fieldConversation: "root-1"})
	if rec.Code != 400 {
		t.Fatalf("want 400 for a missing message, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateEscalateRefusesAWrongToken(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	rec := postCoordinate(s, "/coordinate/escalate", "wrong-token",
		map[string]any{fieldConversation: "root-1", "message": "help"})
	if rec.Code != 401 {
		t.Fatalf("want 401 for a wrong token, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestProjectConversationNamesThePipelineWhenNotCoordinated(t *testing.T) {
	c := &state.ConversationRecord{Name: "conv-1", PipelineRef: "pipeline-a"}
	p := projectConversation(c)
	if p.Pipeline != "pipeline-a" {
		t.Fatalf("want the pipelineRef's name when there is no coordinatorRef, got %q", p.Pipeline)
	}
}

func TestHandleCoordinateReadRejectsBadJSON(t *testing.T) {
	s, _ := coordServer(t)
	req := httptest.NewRequest("POST", "/coordinate/read", strings.NewReader("not json"))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("want 400 for malformed JSON, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateReadChannelRefusesAWrongToken(t *testing.T) {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = "voice-desk", "agent-ops"
	s, _ := coordServer(t, ch)
	rec := postCoordinate(s, "/coordinate/read", "wrong-token", map[string]any{fieldChannel: "voice-desk"})
	if rec.Code != 401 {
		t.Fatalf("want 401 for a wrong channel token, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateReadConversationRefusesAWrongToken(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	rec := postCoordinate(s, "/coordinate/read", "wrong-token", map[string]any{fieldConversation: "root-1"})
	if rec.Code != 401 {
		t.Fatalf("want 401 for a wrong conversation token, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateReadDefaultsTargetToTheCallerItself(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	root.Spec.Title = "the root"
	s, _ := coordServer(t, coordCoordinator("co-a"), root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/read", token, map[string]any{fieldConversation: "root-1"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out conversationProjection
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Name != "root-1" {
		t.Fatalf("omitting target must project the caller itself, got %+v", out)
	}
}

func TestHandleCoordinateReadRefusesAMissingTarget(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")
	rec := postCoordinate(s, "/coordinate/read", token,
		map[string]any{fieldConversation: "root-1", "target": "does-not-exist"})
	if rec.Code != 404 {
		t.Fatalf("want 404 for a missing target, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateReadRefusesADanglingAncestryChain(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	target := &agentopsv1alpha1.Conversation{}
	target.Name, target.Namespace = "target-1", "agent-ops"
	target.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "does-not-exist", Entry: "worker"}
	s, _ := coordServer(t, coordCoordinator("co-a"), root, target)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/read", token,
		map[string]any{fieldConversation: "root-1", "target": "target-1"})
	if rec.Code != 403 {
		t.Fatalf("a target whose ancestry chain breaks before reaching the caller must be refused, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateInvokeRefusesAChannelReaderToken(t *testing.T) {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = "voice-desk", "agent-ops"
	root := coordRoot("root-1", "co-a")
	s, _ := coordServer(t, coordCoordinator("co-a"), root, ch)

	token := channelsdomain.DeriveChannelReaderToken(coordTestMasterKey, "voice-desk")
	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "do it"})
	if rec.Code != 401 {
		t.Fatalf("a channel-reader token must be refused for invoke, got %d: %s", rec.Code, rec.Body.String())
	}
}

// coordMember builds a member conversation the way createMember does: the
// causedBy field AND the label, since Descendants trusts only the field and
// uses the label merely as an index.
func coordMember(name, parent, entry string) *agentopsv1alpha1.Conversation {
	m := &agentopsv1alpha1.Conversation{}
	m.Name, m.Namespace = name, "agent-ops"
	m.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: parent}
	m.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: parent, Entry: entry}
	return m
}

func TestHandleCoordinateAgentsListsTheCallersOwnEntries(t *testing.T) {
	co := coordCoordinator("co-a",
		agentopsv1alpha1.CoordinatorAgentEntry{Name: "worker", Description: "does it", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"}},
	)
	root := coordRoot("root-1", "co-a")
	s, _ := coordServer(t, co, root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/agents", token, map[string]any{fieldConversation: "root-1"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Agents []agentEntryView `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Agents) != 1 || out.Agents[0].Name != "worker" || out.Agents[0].Description != "does it" {
		t.Fatalf("want the single worker entry (name+description only), got %+v", out.Agents)
	}
}

func TestHandleCoordinateAgentsRefusesAWrongToken(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	rec := postCoordinate(s, "/coordinate/agents", "wrong-token", map[string]any{fieldConversation: "root-1"})
	if rec.Code != 401 {
		t.Fatalf("want 401 for a wrong token, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateTreeDefaultsToTheCallersOwnSubtree(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	member := coordMember("member-1", "root-1", "worker")
	grandchild := coordMember("grandchild-1", "member-1", "helper")
	s, _ := coordServer(t, coordCoordinator("co-a"), root, member, grandchild)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/tree", token, map[string]any{fieldConversation: "root-1"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out treeNode
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Name != "root-1" || len(out.Members) != 1 || out.Members[0].Name != "member-1" {
		t.Fatalf("want root-1 with member-1 nested, got %+v", out)
	}
	if len(out.Members[0].Members) != 1 || out.Members[0].Members[0].Name != "grandchild-1" {
		t.Fatalf("want member-1's own member grandchild-1 nested beneath it, got %+v", out.Members[0])
	}
}

func TestHandleCoordinateTreeRefusesATargetOutsideTheCallersSubtree(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	stranger := &agentopsv1alpha1.Conversation{}
	stranger.Name, stranger.Namespace = "stranger-1", "agent-ops"
	s, _ := coordServer(t, coordCoordinator("co-a"), root, stranger)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/tree", token,
		map[string]any{fieldConversation: "root-1", "target": "stranger-1"})
	if rec.Code != 403 {
		t.Fatalf("want 403 for a target outside the caller's own subtree, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateTreeRefusesAWrongToken(t *testing.T) {
	s, _ := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	rec := postCoordinate(s, "/coordinate/tree", "wrong-token", map[string]any{fieldConversation: "root-1"})
	if rec.Code != 401 {
		t.Fatalf("want 401 for a wrong token, got %d: %s", rec.Code, rec.Body.String())
	}
}

// The reaper's own shape: a plain member (no coordinatorRef of its own)
// authenticates /coordinate/open-roots with a token derived against the
// Coordinator its ANCESTOR ROOT names — callerActingForCoordinator's whole
// point (design D-A, coordinator-owner-reach).
func TestHandleCoordinateOpenRootsAuthenticatesAPlainMemberViaItsAncestorRoot(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	reaper := coordMember("reaper-1", "root-1", "reaper")
	incident := coordRoot("incident-1", "co-a")
	s, _ := coordServer(t, coordCoordinator("co-a"), root, reaper, incident)

	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "reaper-1")
	rec := postCoordinate(s, "/coordinate/open-roots", token, map[string]any{fieldConversation: "reaper-1"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Roots []openRootView `json:"roots"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Roots) != 1 || out.Roots[0].Name != "incident-1" {
		t.Fatalf("want only incident-1 (root-1 is the caller's own ancestor root), got %+v", out.Roots)
	}
}

func TestHandleCoordinateOpenRootsRefusesAWrongToken(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	reaper := coordMember("reaper-1", "root-1", "reaper")
	s, _ := coordServer(t, coordCoordinator("co-a"), root, reaper)

	rec := postCoordinate(s, "/coordinate/open-roots", "wrong-token", map[string]any{fieldConversation: "reaper-1"})
	if rec.Code != 401 {
		t.Fatalf("want 401 for a wrong token, got %d: %s", rec.Code, rec.Body.String())
	}
}

// A conversation resolving to no Coordinator at all (plain, no causedBy, no
// coordinatorRef) cannot be authenticated for this reach class — there is no
// name to re-derive a token against, so any presented token is refused
// identically to a wrong one.
func TestHandleCoordinateOpenRootsRefusesACallerWithNoCoordinatorScope(t *testing.T) {
	plain := &agentopsv1alpha1.Conversation{}
	plain.Name, plain.Namespace = "plain-1", "agent-ops"
	s, _ := coordServer(t, plain)

	rec := postCoordinate(s, "/coordinate/open-roots", "anything", map[string]any{fieldConversation: "plain-1"})
	if rec.Code != 401 {
		t.Fatalf("want 401 for a caller with no Coordinator scope, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCoordinateOpenRootsRejectsBadJSON(t *testing.T) {
	s, _ := coordServer(t)
	req := httptest.NewRequest("POST", "/coordinate/open-roots", strings.NewReader("not json"))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("want 400 for malformed JSON, got %d: %s", rec.Code, rec.Body.String())
	}
}

// The widened bound reachable at the HTTP layer: the reaper (a plain member)
// closes a SIBLING root of its own Coordinator it did not directly cause.
func TestHandleCoordinateCloseWidenedBoundPermitsAPlainMemberToCloseASiblingRoot(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	reaper := coordMember("reaper-1", "root-1", "reaper")
	incident := coordRoot("incident-1", "co-a")
	// An alert, not a person's own request — isHumanInitiated must report
	// false for the widened bound to apply.
	incident.Spec.Signal = &agentopsv1alpha1.SignalProvenance{
		SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"},
		Labels:    map[string]string{"alertname": "KubeJobFailed"},
	}
	s, c := coordServer(t, coordCoordinator("co-a"), root, reaper, incident)

	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "reaper-1")
	rec := postCoordinate(s, "/coordinate/close", token,
		map[string]any{fieldConversation: "reaper-1", "target": "incident-1", "reason": "resolved by the reaper"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	drainCoordinateTasks(t, s, rec)
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "incident-1"}, &got)
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatal("the sibling root must be closed, once its task is processed")
	}
}

// The reaper cannot reach its OWN ancestor root through the widened bound,
// even named directly.
func TestHandleCoordinateCloseWidenedBoundRefusesTheCallersOwnAncestorRoot(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	reaper := coordMember("reaper-1", "root-1", "reaper")
	s, c := coordServer(t, coordCoordinator("co-a"), root, reaper)

	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "reaper-1")
	rec := postCoordinate(s, "/coordinate/close", token,
		map[string]any{fieldConversation: "reaper-1", "target": "root-1", "reason": "trying to close my own root"})
	// Accept still succeeds (200): the widened-scope refusal is no longer a
	// cheap read run at accept, so it surfaces only once taskCloseCoordinated
	// runs — see TestHandleCoordinateCloseEnforcesOneHopReach's own comment.
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	drainCoordinateTasks(t, s, rec)
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &got)
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("the reaper must never close its own ancestor root, even once its task is processed")
	}
}

// design D-7/handleCoordinateClose's own doc comment: unlike the other
// close-shaped entry points, /coordinate/close builds NO accept-time
// member cascade at all — its scope check is deferred into the one task
// it submits, and gates the whole subtree, so pre-building member tasks
// ahead of that check would close live descendants before an unauthorized
// request's own task ever got to fail it. A member invoked AFTER accept,
// before the root's own task has actually run, is still found and closed
// because taskCloseCoordinated's own call to Router.CloseCoordinated
// (unchanged) re-lists root-1's live causedBy members FRESH when it runs.
func TestHandleCoordinateCloseAncestorReChecksAMemberInvokedAfterAccept(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	// An alert, not a person's own request — isHumanInitiated must report
	// false, or the self-close below is refused outright.
	root.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	member := coordMember("member-1", "root-1", "worker")
	s, c := coordServer(t, coordCoordinator("co-a"), root, member)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/close", token,
		map[string]any{fieldConversation: "root-1", "reason": "done"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	ids := acceptedIDs(t, rec)
	if len(ids) != 1 {
		t.Fatalf("want ONLY the root's own task (1) — no pre-built member cascade for this verb, got %v", ids)
	}

	// A member invoked AFTER accept — the accept-time walk never saw it, so
	// no task was ever built for it.
	late := coordMember("member-2", "root-1", "worker")
	if err := c.Create(context.Background(), late); err != nil {
		t.Fatal(err)
	}

	drainCoordinateTasks(t, s, rec)

	for _, name := range []string{"member-1", "member-2"} {
		var got agentopsv1alpha1.Conversation
		if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: name}, &got); err != nil {
			t.Fatal(err)
		}
		if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
			t.Fatalf("%s must be closed, including the one invoked after accept, got phase %q", name, got.Status.Phase)
		}
	}
}

// ---- the move stamp (design D-A, aops-mcp-server: "An accepted move is
// recorded on the caller's inflight run") -----------------------------------

// coordRootInflight is a Coordinator root with one run in flight — the shape
// every verb test below starts from, since only an inflight run can be stamped.
func coordRootInflight(name, coordinator, runID string) *agentopsv1alpha1.Conversation {
	c := coordRoot(name, coordinator)
	c.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: runID}
	return c
}

// workerCoordinator is a Coordinator with one invokable `worker` entry and the
// capability/profile its member creation resolves.
func workerCoordinator(name string) []client.Object {
	capability := &agentopsv1alpha1.AgentCapability{}
	capability.Name, capability.Namespace = "cap-worker", "agent-ops"
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Name, profile.Namespace = "profile-worker", "agent-ops"
	capability.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profile.Name}
	co := coordCoordinator(name, agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does it", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	})
	return []client.Object{co, capability, profile}
}

func inflightOf(t *testing.T, c client.Client, name string) *agentopsv1alpha1.InflightRun {
	t.Helper()
	var conv agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: name}, &conv); err != nil {
		t.Fatal(err)
	}
	return conv.Status.Inflight
}

func assertMoved(t *testing.T, c client.Client, name string, want bool) {
	t.Helper()
	inflight := inflightOf(t, c, name)
	if inflight == nil {
		t.Fatalf("the inflight run must survive the verb, got none on %s", name)
	}
	if inflight.Moved != want {
		t.Fatalf("inflight.moved = %v, want %v", inflight.Moved, want)
	}
}

func TestHandleCoordinateInvokeStampsTheMoveOnTheCallersInflightRun(t *testing.T) {
	objs := append(workerCoordinator("co-a"), coordRootInflight("root-1", "co-a", "r1"))
	s, c := coordServer(t, objs...)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "do it"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	assertMoved(t, c, "root-1", true)
}

// An invoke that ATTACHES to a live member is still a delegation, so it is
// still a move — the second invoke of the same entry, with the first run's
// stamp already consumed by a new inflight run.
func TestHandleCoordinateInvokeThatAttachesStampsTheMove(t *testing.T) {
	objs := append(workerCoordinator("co-a"), coordRootInflight("root-1", "co-a", "r1"))
	s, c := coordServer(t, objs...)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	if rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "do it"}); rec.Code != 200 {
		t.Fatalf("first invoke: want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	// A new run on the root: its stamp starts out clear.
	var root agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &root); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(root.DeepCopy())
	root.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r2"}
	if err := c.Status().Patch(context.Background(), &root, patch); err != nil {
		t.Fatal(err)
	}
	assertMoved(t, c, "root-1", false)

	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "worker", "task": "and this too"})
	if rec.Code != 200 {
		t.Fatalf("second invoke: want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["status"] != "attached" {
		t.Fatalf("the second invoke of one entry must attach, got %+v", out)
	}
	assertMoved(t, c, "root-1", true)
}

func TestHandleCoordinateRefusedInvokeStampsNothing(t *testing.T) {
	objs := append(workerCoordinator("co-a"), coordRootInflight("root-1", "co-a", "r1"))
	s, c := coordServer(t, objs...)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/invoke", token,
		map[string]any{fieldConversation: "root-1", "agent": "nobody", "task": "do it"})
	if rec.Code != 403 {
		t.Fatalf("an unknown agent must be refused, got %d: %s", rec.Code, rec.Body.String())
	}
	assertMoved(t, c, "root-1", false)
}

func TestHandleCoordinateAgentsIsAReadAndStampsNothing(t *testing.T) {
	objs := append(workerCoordinator("co-a"), coordRootInflight("root-1", "co-a", "r1"))
	s, c := coordServer(t, objs...)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/agents", token, map[string]any{fieldConversation: "root-1"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	assertMoved(t, c, "root-1", false)
}

func TestHandleCoordinateEscalateStampsTheMove(t *testing.T) {
	s, c := coordServer(t, coordCoordinator("co-a"), coordRootInflight("root-1", "co-a", "r1"))
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/escalate", token,
		map[string]any{fieldConversation: "root-1", "message": "need a person"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	assertMoved(t, c, "root-1", true)
}

// close on the caller itself leaves it Closed — never judged — and the stamp is
// still written, for the record.
func TestHandleCoordinateCloseOnSelfStampsTheMove(t *testing.T) {
	root := coordRootInflight("root-1", "co-a", "r1")
	root.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	s, c := coordServer(t, coordCoordinator("co-a"), root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/close", token,
		map[string]any{fieldConversation: "root-1", "reason": "nothing left to do"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	// The move is stamped at ACCEPT, before the task ever runs — checked
	// here, before draining, to pin that ordering.
	assertMoved(t, c, "root-1", true)
	drainCoordinateTasks(t, s, rec)
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("close on self must close the caller once its task is processed, phase=%s", got.Status.Phase)
	}
	assertMoved(t, c, "root-1", true)
}

// A verb from a pod with no unit: nothing is dispatched, nothing is judged,
// nothing is stamped — and nothing panics.
func TestHandleCoordinateVerbWithNoInflightRunStampsNothing(t *testing.T) {
	s, c := coordServer(t, coordCoordinator("co-a"), coordRoot("root-1", "co-a"))
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	rec := postCoordinate(s, "/coordinate/escalate", token,
		map[string]any{fieldConversation: "root-1", "message": "need a person"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if inflight := inflightOf(t, c, "root-1"); inflight != nil {
		t.Fatalf("no inflight run must be invented by the stamp, got %+v", inflight)
	}
}

// design D-A, mirrored from /coordinate/invoke's own "accepted-then-failed
// still counts as a move": the stamp is written synchronously inside
// handleCoordinateClose, before the task that will eventually refuse the
// close (ErrOutOfScope, closing the reaper's own ancestor root) ever runs.
func TestHandleCoordinateCloseStampsTheMoveEvenWhenItsTaskLaterFails(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	reaper := coordMember("reaper-1", "root-1", "reaper")
	reaper.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r1"}
	s, c := coordServer(t, coordCoordinator("co-a"), root, reaper)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "reaper-1")

	rec := postCoordinate(s, "/coordinate/close", token,
		map[string]any{fieldConversation: "reaper-1", "target": "root-1", "reason": "trying to close my own root"})
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	// Stamped at ACCEPT, on the CALLER's own inflight run (reaper-1) — before
	// the task that will eventually refuse this close has even been claimed.
	assertMoved(t, c, "reaper-1", true)

	drainCoordinateTasks(t, s, rec)
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("the reaper's close of its own ancestor root must still be refused once the task runs")
	}
	// The stamp survives the task's own refusal — it was never conditioned
	// on the eventual outcome.
	assertMoved(t, c, "reaper-1", true)
}

// The aops MCP server forwards the runtime's CONVO_ID, which is the
// conversation's system ID and not its name (conversation-identity). A caller
// is authenticated by that ID; its token is still derived from the name. The
// other fixtures here set ID == name, which is how a lookup by name passed
// for a release before this test existed.
func TestHandleCoordinateAuthenticatesTheCallerByItsSystemID(t *testing.T) {
	root := coordRoot("root-1", "co-a")
	root.UID = "0b1c-system-id"
	s, _ := coordServer(t, coordCoordinator("co-a"), root)
	token := channelsdomain.DeriveCoordinatorToken(coordTestMasterKey, "co-a", "root-1")

	for _, path := range []string{"/coordinate/agents", "/coordinate/read", "/coordinate/tree"} {
		if rec := postCoordinate(s, path, token, map[string]any{fieldConversation: "0b1c-system-id"}); rec.Code != 200 {
			t.Fatalf("%s by system ID: want 200, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}
	// The name is not an identity: a caller declaring it is refused.
	if rec := postCoordinate(s, "/coordinate/agents", token, map[string]any{fieldConversation: "root-1"}); rec.Code != 401 {
		t.Fatalf("a name must not authenticate a caller, got %d: %s", rec.Code, rec.Body.String())
	}
}
