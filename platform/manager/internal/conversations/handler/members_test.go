// The conversation mechanics a coordinated verb leans on: listing a subtree and
// appending a member's result to its parent exactly once. The verbs themselves
// are tested in the coordination module.
package handler

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
)

func coordFixture(t *testing.T, objs ...client.Object) (*Router, client.Client) {
	t.Helper()
	return coordFixtureIntercepting(t, interceptor.Funcs{}, objs...)
}

// coordFixtureIntercepting is coordFixture with the fake client's calls
// routed through funcs — a nil entry falls through to the fake unchanged.
func coordFixtureIntercepting(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) (*Router, client.Client) {
	t.Helper()
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(objs...).
		WithInterceptorFuncs(withAutoUID(funcs)).Build()
	q := &channelshandler.OpQueue{Conversations: newTestStore(c), Runs: newTestRuns(c), Registry: channelshandler.NewRegistry(), Transport: testBus()}
	p := peersOver(t, peerWorld{c: c, ns: testNS, q: q, store: newTestStore(c), runs: newTestRuns(c), rt: runtimes.Config{}})
	return &Router{Client: c, Reader: c, Conversations: newTestStore(c), Runs: newTestRuns(c), Blobs: newTestBlobs(c), Inputs: newTestInputs(c), Namespaces: kernel.Namespaces{Control: testNS, Conversations: testNS}, Ops: NewOutbox(p), Peers: p}, c
}

// withAutoUID mints a UID for a conversation CREATED mid-test (e.g. a new
// coordinated member via InvokeMember), the way a real backend would —
// the fake client never does. Falls through to any caller-supplied Create
// func first, mirroring interceptor.Funcs' own nil-falls-through contract.
func withAutoUID(funcs interceptor.Funcs) interceptor.Funcs {
	inner := funcs.Create
	funcs.Create = func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if obj.GetUID() == "" {
			obj.SetUID(types.UID(obj.GetName()))
		}
		if inner != nil {
			return inner(ctx, c, obj, opts...)
		}
		return c.Create(ctx, obj, opts...)
	}
	return funcs
}

func testCoordinator(name string, agents ...agentopsv1alpha1.CoordinatorAgentEntry) *agentopsv1alpha1.Coordinator {
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = name, testNS
	co.Spec.Agents = agents
	return co
}

// coordinatorRoot is an UNCAUSED root conversation whose entry point is a
// Coordinator — the shape createConversationForGroup would have produced.
func coordinatorRoot(name, coordinator string) *agentopsv1alpha1.Conversation {
	c := &agentopsv1alpha1.Conversation{}
	c.Name, c.Namespace = name, testNS
	c.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: coordinator}
	return c
}

// memberOf is the member record "member-1" caused by the given provenance.
func memberOf(causedBy *state.Provenance) *state.ConversationRecord {
	return &state.ConversationRecord{ID: "member-1", Name: "member-1", CausedBy: causedBy}
}

func TestAppendMemberResultSkipsAClosedParent(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	parent.Status.Phase = agentopsv1alpha1.ConversationClosed
	r, _ := coordFixture(t, testCoordinator("co-a"), parent)

	err := r.AppendMemberResult(context.Background(),
		memberOf(&state.Provenance{Parent: "root-1", Entry: "worker"}), "member:member-1:r1", "the result")
	if err != nil {
		t.Fatal(err)
	}
	if got := waitingOf(t, r, "root-1"); len(got) != 0 {
		t.Fatalf("a closed parent gets nothing appended, got %+v", got)
	}
}

func TestAppendMemberResultIsIdempotentPerDedupID(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), parent)

	causedBy := &state.Provenance{Parent: "root-1", Entry: "worker"}
	for i := 0; i < 2; i++ {
		if err := r.AppendMemberResult(context.Background(), memberOf(causedBy), "member:member-1:r1", "the result"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(waitingOf(t, r, "root-1")); n != 1 {
		t.Fatalf("the same dedup id must append once while pending, got %d inputs", n)
	}
}

func TestAppendMemberResultSkipsNilOrSelfReferencingProvenance(t *testing.T) {
	r, _ := coordFixture(t)

	if err := r.AppendMemberResult(context.Background(), memberOf(nil), "id-1", "result"); err != nil {
		t.Fatalf("a nil provenance must be a no-op, got %v", err)
	}
	self := &state.Provenance{Parent: "member-1", Entry: "worker"}
	if err := r.AppendMemberResult(context.Background(), memberOf(self), "id-2", "result"); err != nil {
		t.Fatalf("a self-referencing provenance must be a no-op, got %v", err)
	}
}

func TestAppendMemberResultIgnoresAMissingParent(t *testing.T) {
	r, _ := coordFixture(t)

	err := r.AppendMemberResult(context.Background(),
		memberOf(&state.Provenance{Parent: "does-not-exist", Entry: "worker"}), "id-1", "result")
	if err != nil {
		t.Fatalf("a missing parent must be ignored, not error, got %v", err)
	}
}

func TestDescendantsWalksMultipleLevelsAndSkipsStaleLabels(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", testNS
	member.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: root.Name}
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "worker"}

	grandchild := &agentopsv1alpha1.Conversation{}
	grandchild.Name, grandchild.Namespace = "grandchild-1", testNS
	grandchild.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: member.Name}
	grandchild.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: member.Name, Entry: "helper"}

	staleLabel := &agentopsv1alpha1.Conversation{}
	staleLabel.Name, staleLabel.Namespace = "stale-1", testNS
	staleLabel.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: root.Name}
	staleLabel.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "someone-else", Entry: "worker"}

	r, _ := coordFixture(t, testCoordinator("co-a"), root, member, grandchild, staleLabel)
	got, err := r.Descendants(context.Background(), root.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want member-1 and grandchild-1 only (the stale label excluded), got %d: %+v", len(got), got)
	}
	names := map[string]bool{}
	for _, d := range got {
		names[d.Name] = true
	}
	if !names["member-1"] || !names["grandchild-1"] {
		t.Fatalf("want member-1 and grandchild-1, got %v", names)
	}
}

// A conversation recreated under a reused Name gets a FRESH id (AllocateName
// permits the reuse, UIDs never repeat) — so a decoy still labeled for the
// OLD life's id must not attach to the NEW root sharing its name
// (conversation-identity Decision 1/7). Descendants resolves strictly by ID;
// a Name-keyed walk would have let the decoy through.
func TestDescendantsExcludesADecoyLabeledForAPriorLifesID(t *testing.T) {
	newRoot := coordinatorRoot("root-1", "co-a")
	newRoot.UID = types.UID("root-1-new-id")

	decoy := &agentopsv1alpha1.Conversation{}
	decoy.Name, decoy.Namespace = "decoy-1", testNS
	decoy.UID = types.UID("decoy-id")
	// Labeled and spec'd for the OLD life of "root-1", which no longer exists
	// under this id — only the NAME was reused, not the conversation.
	decoy.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: "root-1-old-id"}
	decoy.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1-old-id", Entry: "worker"}

	liveMember := &agentopsv1alpha1.Conversation{}
	liveMember.Name, liveMember.Namespace = "member-1", testNS
	liveMember.UID = types.UID("member-1-id")
	liveMember.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: "root-1-new-id"}
	liveMember.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1-new-id", Entry: "worker"}

	r, _ := coordFixture(t, testCoordinator("co-a"), newRoot, decoy, liveMember)
	got, err := r.Descendants(context.Background(), string(newRoot.UID))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "member-1" {
		t.Fatalf("want member-1 only, the decoy's stale id excluded: %+v", got)
	}
}

func TestDescendantsOfALeafIsEmpty(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), root)
	got, err := r.Descendants(context.Background(), root.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("want no descendants, got %+v", got)
	}
}
