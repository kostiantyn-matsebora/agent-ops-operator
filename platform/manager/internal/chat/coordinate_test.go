package chat

import (
	"context"
	"errors"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// queuedInputs reads what InvokeMember/escalate/AppendMemberResult submitted
// onto name's own "in.conversation" queue key — the bus, never
// conv.Spec.Inputs, now that chat's append paths submit there instead
// (design conversation-inputs-on-convoy-queues).
func queuedInputs(t *testing.T, bus commandbus.Bus, name string) []state.InputItem {
	t.Helper()
	items, err := convinput.Waiting(context.Background(), bus, name)
	if err != nil {
		t.Fatalf("read queue of %s: %v", name, err)
	}
	return items
}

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
	bus := testBus()
	q := &OpQueue{Conversations: newTestStore(c), Runs: newTestRuns(c), Registry: NewRegistry(), Bus: bus}
	return &Router{Client: c, Reader: c, Conversations: newTestStore(c), Runs: newTestRuns(c), Blobs: newTestBlobs(c), Namespaces: namespace.Namespaces{Control: testNS, Conversations: testNS}, Ops: q, Bus: bus}, c
}

// statusPatchRecorder is a SubResourceUpdate interceptor that records the name
// of every object whose status is patched, in call order, and refuses the
// patch for failOn while it is set — the close cascade's only status write is
// closeConversationReason's, so the recorded order IS the close order.
type statusPatchRecorder struct {
	order  []string
	failOn string
	err    error
}

func (rec *statusPatchRecorder) update(ctx context.Context, cli client.Client, subResourceName string,
	obj client.Object, opts ...client.SubResourceUpdateOption) error {
	if rec.failOn != "" && obj.GetName() == rec.failOn {
		return rec.err
	}
	rec.order = append(rec.order, obj.GetName())
	return cli.SubResource(subResourceName).Update(ctx, obj, opts...)
}

func (rec *statusPatchRecorder) funcs() interceptor.Funcs {
	return interceptor.Funcs{SubResourceUpdate: rec.update}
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

// causedMember is a LIVE member conversation of parent, labelled and
// provenance-stamped the way createMember produces one.
func causedMember(name, parent, entry string) *agentopsv1alpha1.Conversation {
	m := &agentopsv1alpha1.Conversation{}
	m.Name, m.Namespace = name, testNS
	m.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: parent, Entry: entry}
	m.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: parent}
	return m
}

// closedConversation fetches name's current state from c, failing the test on
// a missing object.
func closedConversation(t *testing.T, c client.Client, name string) agentopsv1alpha1.Conversation {
	t.Helper()
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: name}, &got); err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	return got
}

// assertClosedWith fails unless every name is Closed carrying exactly reason.
func assertClosedWith(t *testing.T, c client.Client, reason string, names ...string) {
	t.Helper()
	for _, name := range names {
		got := closedConversation(t, c, name)
		if got.Status.Phase != agentopsv1alpha1.ConversationClosed || got.Status.CloseReason != reason {
			t.Fatalf("%s must be Closed with reason %q, got %+v", name, reason, got.Status)
		}
	}
}

// assertOpen fails if any name has reached Closed.
func assertOpen(t *testing.T, c client.Client, names ...string) {
	t.Helper()
	for _, name := range names {
		if got := closedConversation(t, c, name); got.Status.Phase == agentopsv1alpha1.ConversationClosed {
			t.Fatalf("%s must still be open, got %+v", name, got.Status)
		}
	}
}

func testProfile(name string) *agentopsv1alpha1.AgentProfile {
	p := &agentopsv1alpha1.AgentProfile{}
	p.Name, p.Namespace = name, testNS
	return p
}

func testCapability(name, profile string) *agentopsv1alpha1.AgentCapability {
	c := &agentopsv1alpha1.AgentCapability{}
	c.Name, c.Namespace = name, testNS
	c.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profile}
	return c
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

func TestInvokeMemberCreatesANewConversation(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	r, c := coordFixture(t, co, caller, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))

	result, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "look into it")
	if err != nil {
		t.Fatalf("InvokeMember: %v", err)
	}
	if !result.Created {
		t.Fatalf("want a newly created member, got attached to %s", result.Member)
	}

	var member agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: result.Member}, &member); err != nil {
		t.Fatalf("member not created: %v", err)
	}
	if member.Spec.CausedBy == nil || member.Spec.CausedBy.Parent != caller.Name || member.Spec.CausedBy.Entry != "worker" {
		t.Fatalf("causedBy must name the caller and the entry, got %+v", member.Spec.CausedBy)
	}
	if len(member.Spec.ChannelRefs) != 0 {
		t.Fatalf("a caused conversation binds no channel, got %v", member.Spec.ChannelRefs)
	}
	if member.Spec.ProfileRef.Name != "profile-worker" {
		t.Fatalf("capability not resolved: %+v", member.Spec.ProfileRef)
	}
	queued := queuedInputs(t, r.Bus, result.Member)
	if len(queued) != 1 || queued[0].Payload != "look into it" {
		t.Fatalf("task must be queued as the member's first input, got %+v", queued)
	}
	if queued[0].Origin == nil || queued[0].Origin.Kind != string(agentopsv1alpha1.OriginMember) ||
		queued[0].Origin.Name != caller.Name || queued[0].Origin.Entry != "worker" {
		t.Fatalf("the task's origin must cross the causedBy edge, got %+v", queued[0].Origin)
	}
}

// The invoke is a hop the topology can draw: Coordinator -> the capability (or
// nested Coordinator) the entry names. conversation.created joins two
// conversations, neither a wiring node, so alone it moves nothing on the graph.
type agentInvokedHopCase struct {
	name, wantKind, wantName string
	entry                    agentopsv1alpha1.CoordinatorAgentEntry
	extra                    []client.Object
}

func TestInvokeMemberEmitsAnAgentInvokedHop(t *testing.T) {
	for _, tc := range []agentInvokedHopCase{
		{"capability", activity.NodeCapability, "cap-worker",
			agentopsv1alpha1.CoordinatorAgentEntry{Name: "worker", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"}},
			[]client.Object{testCapability("cap-worker", "profile-worker"), testProfile("profile-worker")}},
		{"nested coordinator", activity.NodeCoordinator, "co-b",
			agentopsv1alpha1.CoordinatorAgentEntry{Name: "nested", CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: "co-b"}},
			[]client.Object{testCoordinator("co-b")}},
	} {
		t.Run(tc.name, func(t *testing.T) { testAgentInvokedHop(t, tc) })
	}
}

func testAgentInvokedHop(t *testing.T, tc agentInvokedHopCase) {
	t.Helper()
	root := coordinatorRoot("root-1", "co-a")
	objs := append([]client.Object{testCoordinator("co-a", tc.entry), root}, tc.extra...)
	r, _ := coordFixture(t, objs...)
	r.Activity = activity.New(50)

	out, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, root.Name), tc.entry.Name, "go")
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	events, _ := r.Activity.Since("", 0)
	n := 0
	for i := range events {
		e := &events[i]
		if e.Kind != activity.KindAgentInvoked {
			continue
		}
		n++
		if e.From == nil || e.From.Kind != activity.NodeCoordinator || e.From.Name != "co-a" ||
			e.To == nil || e.To.Kind != tc.wantKind || e.To.Name != tc.wantName || e.Conversation != out.Member {
			t.Fatalf("agent.invoked must run co-a -> %s/%s for %s, got %+v", tc.wantKind, tc.wantName, out.Member, e)
		}
	}
	if n != 1 {
		t.Fatalf("want exactly one agent.invoked, got %d", n)
	}
}

// A task handed to a LIVE member is an invoke too, and the usual one: only the
// first call of an entry creates a member. The edge must light for it as well.
func TestInvokeMemberAttachingToALiveMemberEmitsAnAgentInvokedHop(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{Name: "worker", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"}}
	root := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a", entry), root, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))
	r.Activity = activity.New(50)

	first, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, root.Name), "worker", "one")
	if err != nil || !first.Created {
		t.Fatalf("first invoke: %+v %v", first, err)
	}
	second, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, root.Name), "worker", "two")
	if err != nil || second.Created || second.Member != first.Member {
		t.Fatalf("second invoke must attach to %s: %+v %v", first.Member, second, err)
	}
	events, _ := r.Activity.Since("", 0)
	n := 0
	for _, e := range events {
		if e.Kind == activity.KindAgentInvoked && e.To != nil && e.To.Name == "cap-worker" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("want one agent.invoked per invoke (2), got %d", n)
	}
}

func TestInvokeMemberAttachesToALiveMemberOfTheSameEntry(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, co, caller, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))

	first, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "first task")
	if err != nil {
		t.Fatalf("first invoke: %v", err)
	}
	second, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "second task")
	if err != nil {
		t.Fatalf("second invoke: %v", err)
	}
	if second.Created {
		t.Fatalf("a second invoke of the same entry from the same parent must attach, not create")
	}
	if second.Member != first.Member {
		t.Fatalf("attach must name the SAME member: first=%s second=%s", first.Member, second.Member)
	}
	// A convoy queue blocks a key's second message while its first is
	// unsettled, so Peek sees neither until the first is claimed AND
	// settled (commandbus's own blockedByKey rule). Settling it off proves
	// the SECOND submit landed rather than replacing the first: there is
	// still one more behind it, now visible.
	claimer, ok := r.Bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatalf("bus %T has no ClaimKey", r.Bus)
	}
	task, err := claimer.ClaimKey(context.Background(), convinput.Queue, commandbus.Key(first.Member), "test")
	if err != nil {
		t.Fatalf("claim the first queued input: %v", err)
	}
	if err := r.Bus.Settle(context.Background(), task.UID, task.Lease.Token); err != nil {
		t.Fatalf("settle the first queued input: %v", err)
	}
	if n := len(queuedInputs(t, r.Bus, first.Member)); n != 1 {
		t.Fatalf("attach appends a second input rather than replacing, got %d still queued behind the first", n)
	}
}

func TestInvokeMemberRefusesAnUnknownAgent(t *testing.T) {
	co := testCoordinator("co-a")
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, co, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "nope", "task"); err != ErrUnknownAgent {
		t.Fatalf("want ErrUnknownAgent, got %v", err)
	}
}

func TestInvokeMemberRefusesANonCoordinatorCaller(t *testing.T) {
	caller := &agentopsv1alpha1.Conversation{}
	caller.Name, caller.Namespace = "plain-1", testNS
	r, _ := coordFixture(t, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "task"); err != ErrNotCoordinatorRoot {
		t.Fatalf("want ErrNotCoordinatorRoot, got %v", err)
	}
}

// A repeated Coordinator in the chain is a CYCLE (design D-E2): coordinator A
// invokes B, and B's own agents[] loops back to A.
func TestInvokeMemberRefusesACycle(t *testing.T) {
	coA := testCoordinator("co-a")
	coB := testCoordinator("co-b", agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "loopback", Description: "back to A",
		CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: "co-a"},
	})
	root := coordinatorRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", testNS
	member.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-b"}
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "to-b"}

	r, _ := coordFixture(t, coA, coB, root, member)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, member.Name), "loopback", "task"); err != ErrCoordinatorCycle {
		t.Fatalf("want ErrCoordinatorCycle, got %v", err)
	}
}

// A DIRECT cycle: co-a's own agents[] entry loops straight back to co-a, and
// the caller is co-a's own root — no ancestor walk needed to see it.
func TestInvokeMemberRefusesADirectCycle(t *testing.T) {
	coA := testCoordinator("co-a", agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "loopback", Description: "back to itself",
		CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: "co-a"},
	})
	root := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, coA, root)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, root.Name), "loopback", "task"); err != ErrCoordinatorCycle {
		t.Fatalf("want ErrCoordinatorCycle, got %v", err)
	}
}

// createMember's `entry.CoordinatorRef != nil` branch — a genuine invoke of a
// NESTED Coordinator, as opposed to the cycle tests above, which all refuse
// before reaching it, or TestNestedCoordinatorBudgetIsIndependentOfItsAncestor
// below, which pre-creates its nested conversation by hand.
func TestInvokeMemberCreatesANestedCoordinatorMember(t *testing.T) {
	coB := testCoordinator("co-b")
	coB.Spec.Limits = &agentopsv1alpha1.CoordinatorLimits{MaxAgents: 3}
	coB.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "esc-b"}}
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "nested", Description: "delegates to another coordinator",
		CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: "co-b"},
	}
	coA := testCoordinator("co-a", entry)
	root := coordinatorRoot("root-1", "co-a")
	r, c := coordFixture(t, coA, coB, root)

	out, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, root.Name), "nested", "delegate this")
	if err != nil {
		t.Fatalf("invoke: %v", err)
	}
	if !out.Created {
		t.Fatalf("want a newly created member")
	}
	var member agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: out.Member}, &member); err != nil {
		t.Fatal(err)
	}
	if member.Spec.CoordinatorRef == nil || member.Spec.CoordinatorRef.Name != "co-b" {
		t.Fatalf("a nested member must carry the invoked Coordinator's own ref, got %+v", member.Spec.CoordinatorRef)
	}
	if len(member.Spec.EscalationChannelRefs) != 1 || member.Spec.EscalationChannelRefs[0].Name != "esc-b" {
		t.Fatalf("a nested member must snapshot its own Coordinator's escalation channels, got %v", member.Spec.EscalationChannelRefs)
	}
	if member.Status.Budget == nil || member.Status.Budget.MaxAgents != 3 {
		t.Fatalf("a nested member must snapshot its own Coordinator's limits as its budget, got %+v", member.Status.Budget)
	}
}

// Nesting never pools a budget across levels (design D-E): a NESTED
// Coordinator's own conversation enforces only ITS OWN snapshotted limits,
// independent of its ancestor's — spending the nested one's budget must not
// touch the ancestor's.
func TestNestedCoordinatorBudgetIsIndependentOfItsAncestor(t *testing.T) {
	coA := testCoordinator("co-a") // the ancestor invokes no further agents in this test
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "helper", Description: "a nested helper",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-helper"},
	}
	coB := testCoordinator("co-b", entry)
	root := coordinatorRoot("root-1", "co-a")
	root.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxAgents: 5, AgentsInvoked: 0}
	nested := &agentopsv1alpha1.Conversation{}
	nested.Name, nested.Namespace = "nested-1", testNS
	nested.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "to-b"}
	nested.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-b"}
	nested.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxAgents: 1, AgentsInvoked: 0}

	r, c := coordFixture(t, coA, coB, root, nested, testCapability("cap-helper", "profile-helper"), testProfile("profile-helper"))

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, nested.Name), "helper", "task"); err != nil {
		t.Fatalf("InvokeMember on the nested coordinator: %v", err)
	}
	var gotNested, gotRoot agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: nested.Name}, &gotNested)
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: root.Name}, &gotRoot)
	if gotNested.Status.Budget.AgentsInvoked != 1 {
		t.Fatalf("the NESTED conversation's own budget must count the invoke, got %+v", gotNested.Status.Budget)
	}
	if gotRoot.Status.Budget.AgentsInvoked != 0 {
		t.Fatalf("the ANCESTOR's budget must be untouched by a nested level's invoke, got %+v", gotRoot.Status.Budget)
	}
}

func TestInvokeMemberRefusesAtMaxAgentsAndClosesTheCaller(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxAgents: 1, AgentsInvoked: 1}
	r, c := coordFixture(t, co, caller, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "task"); err != ErrMaxAgents {
		t.Fatalf("want ErrMaxAgents, got %v", err)
	}
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: caller.Name}, &got); err != nil {
		t.Fatal(err)
	}
	// The caller here is the UNCAUSED root, so budget-exceeded ESCALATES it
	// (design D-D/D-E) rather than closing it — the digest opens a human
	// thread and the root stays open.
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("budget-exceeded on the uncaused root must escalate, never close it")
	}
	if got.Status.EscalatedAt == nil {
		t.Fatal("a spent maxAgents budget must escalate the caller")
	}
	if !strings.Contains(got.Status.EscalationMessage, "budget-exceeded") {
		t.Fatalf("the digest must say why, got %q", got.Status.EscalationMessage)
	}
}

// The SAME edge on a NESTED caller (one carrying causedBy) bubbles instead:
// budget-exceeded closes it, and the digest lands on ITS OWN parent.
func TestInvokeMemberRefusesAtMaxAgentsAndBubblesWhenCallerIsNested(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	co := testCoordinator("co-b", entry)
	root := coordinatorRoot("root-1", "co-a")
	nestedCaller := &agentopsv1alpha1.Conversation{}
	nestedCaller.Name, nestedCaller.Namespace = "member-1", testNS
	nestedCaller.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "to-b"}
	nestedCaller.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-b"}
	nestedCaller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxAgents: 1, AgentsInvoked: 1}

	r, c := coordFixture(t, testCoordinator("co-a"), co, root, nestedCaller,
		testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, nestedCaller.Name), "worker", "task"); err != ErrMaxAgents {
		t.Fatalf("want ErrMaxAgents, got %v", err)
	}
	var gotCaller, gotRoot agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: nestedCaller.Name}, &gotCaller)
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: root.Name}, &gotRoot)

	if gotCaller.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("a nested caller's spent budget closes it via the bubble, phase=%s", gotCaller.Status.Phase)
	}
	if !strings.Contains(gotCaller.Status.CloseReason, "budget-exceeded") {
		t.Fatalf("closeReason must say why, got %q", gotCaller.Status.CloseReason)
	}
	if n := len(queuedInputs(t, r.Bus, root.Name)); n != 1 {
		t.Fatalf("the bubble must land as an input on the parent, got %d", n)
	}
}

func TestCloseCoordinatedSelf(t *testing.T) {
	caller := coordinatorRoot("root-1", "co-a")
	caller.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	r, c := coordFixture(t, testCoordinator("co-a"), caller)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, caller.Name), "root-1", "resolved: done"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "root-1"}, &got)
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed || got.Status.CloseReason != "resolved: done" {
		t.Fatalf("self-close must succeed and record the reason: %+v", got.Status)
	}
}

func TestCloseCoordinatedRequiresAReason(t *testing.T) {
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), caller)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, caller.Name), "root-1", ""); err == nil {
		t.Fatal("a coordinator's close with no reason must be refused")
	}
}

func TestCloseCoordinatedDirectMemberCascadesToGrandchildren(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", testNS
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "worker"}
	member.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: root.Name}
	grandchild := &agentopsv1alpha1.Conversation{}
	grandchild.Name, grandchild.Namespace = "grandchild-1", testNS
	grandchild.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: member.Name, Entry: "helper"}
	grandchild.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: member.Name}

	r, c := coordFixture(t, testCoordinator("co-a"), root, member, grandchild)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, root.Name), member.Name, "budget-exceeded"); err != nil {
		t.Fatal(err)
	}
	var gotMember, gotGrandchild agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: member.Name}, &gotMember)
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: grandchild.Name}, &gotGrandchild)
	if gotMember.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("the direct member must close, got %s", gotMember.Status.Phase)
	}
	if gotGrandchild.Status.Phase != agentopsv1alpha1.ConversationClosed || gotGrandchild.Status.CloseReason != "budget-exceeded" {
		t.Fatalf("closing a member must cascade to ITS member with the same reason, got %+v", gotGrandchild.Status)
	}
}

// conversation-close, "Children first": a root's cascade closes the
// grandchild, then its parent, then the sibling, and the root LAST — every one
// with the same reason verbatim. The fake client lists members sorted by
// name, so member-1 (with the grandchild) is walked before member-2.
func TestCloseCoordinatedCascadeClosesChildrenBeforeAncestors(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	root.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	member := causedMember("member-1", root.Name, "worker")
	grandchild := causedMember("grandchild-1", member.Name, "helper")
	sibling := causedMember("member-2", root.Name, "reviewer")
	rec := &statusPatchRecorder{}
	r, c := coordFixtureIntercepting(t, rec.funcs(), testCoordinator("co-a"), root, member, grandchild, sibling)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, root.Name), root.Name, "resolved: done"); err != nil {
		t.Fatal(err)
	}
	want := []string{grandchild.Name, member.Name, sibling.Name, root.Name}
	if strings.Join(rec.order, ",") != strings.Join(want, ",") {
		t.Fatalf("close order = %v, want children before every ancestor: %v", rec.order, want)
	}
	assertClosedWith(t, c, "resolved: done", want...)
}

// conversation-close, "A failure leaves the root open": a member's close
// failing part-way through leaves the root OPEN over the members already
// walked, and a second close resumes from the open ones — never a closed root
// over members nothing can reach.
func TestCloseCoordinatedCascadeFailureLeavesTheRootOpenAndResumes(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	root.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	member := causedMember("member-1", root.Name, "worker")
	grandchild := causedMember("grandchild-1", member.Name, "helper")
	sibling := causedMember("member-2", root.Name, "reviewer")
	boom := errors.New("boom")
	rec := &statusPatchRecorder{failOn: sibling.Name, err: boom}
	r, c := coordFixtureIntercepting(t, rec.funcs(), testCoordinator("co-a"), root, member, grandchild, sibling)

	err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, root.Name), root.Name, "resolved: done")
	if !errors.Is(err, boom) {
		t.Fatalf("the member's failure must surface, got %v", err)
	}
	assertClosedWith(t, c, "resolved: done", grandchild.Name, member.Name)
	assertOpen(t, c, sibling.Name, root.Name)

	rec.failOn = ""
	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, root.Name), root.Name, "resolved: done"); err != nil {
		t.Fatalf("a repeated close must resume from the open members, got %v", err)
	}
	assertClosedWith(t, c, "resolved: done", grandchild.Name, member.Name, sibling.Name, root.Name)
	// The resumed walk skips the two already closed: only the sibling and
	// the root are patched the second time, in that order.
	want := []string{grandchild.Name, member.Name, sibling.Name, root.Name}
	if strings.Join(rec.order, ",") != strings.Join(want, ",") {
		t.Fatalf("status patches = %v, want %v (no re-close of an already-Closed member)", rec.order, want)
	}
}

func TestCloseCoordinatedRefusesAGrandchildDirectly(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", testNS
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "worker"}
	grandchild := &agentopsv1alpha1.Conversation{}
	grandchild.Name, grandchild.Namespace = "grandchild-1", testNS
	grandchild.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: member.Name, Entry: "helper"}

	r, c := coordFixture(t, testCoordinator("co-a"), root, member, grandchild)

	err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, root.Name), grandchild.Name, "trying to reach too far")
	if err != ErrOutOfScope {
		t.Fatalf("want ErrOutOfScope, got %v", err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: grandchild.Name}, &got)
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("an out-of-scope close must change nothing")
	}
}

// TestEscalateUncausedRootPostsIntoAlreadyBoundChannelsAndStampsTheDigest
// pins coordinator-unconditional-channels: an uncaused root's ChannelRefs are
// already bound at creation (the fixture sets them exactly as
// createConversationForGroup/CreateTaskConversation now do, from
// coordinatorClaimant.BoundChannelRefs), so Escalate must leave them
// untouched — it only stamps status, it never (re)binds anything.
func TestEscalateUncausedRootPostsIntoAlreadyBoundChannelsAndStampsTheDigest(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	root.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "ops-desk"}}
	root.Spec.EscalationChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "ops-desk"}}
	r, c := coordFixture(t, testCoordinator("co-a"), root, nsChannel("ops-desk", "telegram"))

	if err := r.Escalate(context.Background(), recOf(t, r.Conversations, root.Name), "3 members failed, see the tree"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: root.Name}, &got)
	if len(got.Spec.ChannelRefs) != 1 || got.Spec.ChannelRefs[0].Name != "ops-desk" {
		t.Fatalf("escalate must leave the already-bound channels exactly as they were, got %v", got.Spec.ChannelRefs)
	}
	if got.Status.EscalatedAt == nil {
		t.Fatal("escalatedAt must be stamped")
	}
	if got.Status.EscalationMessage != "3 members failed, see the tree" {
		t.Fatalf("the digest must be recorded, got %q", got.Status.EscalationMessage)
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("escalating the uncaused root must NOT close it")
	}
}

// TestEscalateUncausedRootNeverOverwritesAWiderBoundChannelSet pins the
// addressed-chat-origin case: ChannelRefs may carry MORE than
// EscalationChannelRefs (the addressing channel, folded in by
// router.boundChannels). Escalate must never replace ChannelRefs with the
// narrower EscalationChannelRefs snapshot — that would UNBIND the addressing
// channel the moment the agent escalates.
func TestEscalateUncausedRootNeverOverwritesAWiderBoundChannelSet(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	root.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "ops-desk"}, {Name: "telegram-adhoc"}}
	root.Spec.EscalationChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "ops-desk"}}
	r, c := coordFixture(t, testCoordinator("co-a"), root, nsChannel("ops-desk", "telegram"), nsChannel("telegram-adhoc", "telegram"))

	if err := r.Escalate(context.Background(), recOf(t, r.Conversations, root.Name), "need a human"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: root.Name}, &got)
	if len(got.Spec.ChannelRefs) != 2 {
		t.Fatalf("escalate must not narrow ChannelRefs to the Coordinator's own declared set, got %v", got.Spec.ChannelRefs)
	}
}

func TestEscalateMemberBubblesToItsParentInsteadOfOpeningAThread(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", testNS
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "worker"}
	member.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-b"} // itself nested
	member.Spec.EscalationChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "should-never-be-bound"}}

	r, c := coordFixture(t, testCoordinator("co-a"), testCoordinator("co-b"), root, member)

	if err := r.Escalate(context.Background(), recOf(t, r.Conversations, member.Name), "stuck, need a human"); err != nil {
		t.Fatal(err)
	}
	var gotMember, gotRoot agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: member.Name}, &gotMember)
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: root.Name}, &gotRoot)

	if gotMember.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("a nested escalate closes the member, got %s", gotMember.Status.Phase)
	}
	if gotMember.Status.CloseReason != "stuck, need a human" {
		t.Fatalf("closeReason must be the escalate message, got %q", gotMember.Status.CloseReason)
	}
	if len(gotMember.Spec.ChannelRefs) != 0 {
		t.Fatal("a bubbled escalation must never bind a channel")
	}
	queued := queuedInputs(t, r.Bus, root.Name)
	if len(queued) != 1 || queued[0].Payload != "stuck, need a human" {
		t.Fatalf("the bubble must land as an input on the parent, got %+v", queued)
	}
	if gotRoot.Status.EscalatedAt != nil {
		t.Fatal("a bubble must never open a thread on the parent")
	}
}

// async-command-bus design D-8: the member-escalate append id used to embed
// time.Now().UnixNano(), so a REDELIVERY of the same escalate call — a
// retried /work/done report, or a re-claimed commandbus task once this
// path is enqueued — minted a fresh id every time and the dedup check in
// appendInputIdempotent never matched anything, landing the same result on
// the parent twice. Escalate twice in a row, before the parent has
// processed (and pruned) the first append, and the second must be a no-op.
func TestEscalateMemberRedeliveryAppendsTheResultOnlyOnce(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	member := causedMember("member-1", root.Name, "worker")
	r, _ := coordFixture(t, testCoordinator("co-a"), root, member)

	if err := r.Escalate(context.Background(), recOf(t, r.Conversations, member.Name), "stuck"); err != nil {
		t.Fatal(err)
	}
	// The redelivery: the member is already Closed (closeWithCascade no-ops
	// on it), but the append must still be attempted and must still dedup.
	if err := r.Escalate(context.Background(), recOf(t, r.Conversations, member.Name), "stuck"); err != nil {
		t.Fatal(err)
	}
	if n := len(queuedInputs(t, r.Bus, root.Name)); n != 1 {
		t.Fatalf("a redelivered escalate must append its result once, got %d inputs", n)
	}
}

func TestAppendMemberResultSkipsAClosedParent(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	parent.Status.Phase = agentopsv1alpha1.ConversationClosed
	r, c := coordFixture(t, testCoordinator("co-a"), parent)

	err := r.AppendMemberResult(context.Background(),
		&state.Provenance{Parent: "root-1", Entry: "worker"}, "member-1", "member-1", "member:member-1:r1", "the result")
	if err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "root-1"}, &got)
	if len(got.Spec.Inputs) != 0 {
		t.Fatalf("a closed parent gets nothing appended, got %+v", got.Spec.Inputs)
	}
}

func TestAppendMemberResultIsIdempotentPerDedupID(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), parent)

	causedBy := &state.Provenance{Parent: "root-1", Entry: "worker"}
	for i := 0; i < 2; i++ {
		if err := r.AppendMemberResult(context.Background(), causedBy, "member-1", "member-1", "member:member-1:r1", "the result"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(queuedInputs(t, r.Bus, "root-1")); n != 1 {
		t.Fatalf("the same dedup id must append once while pending, got %d inputs", n)
	}
}

// TestAppendMemberResultTouchesTheParentsLastActivity guards the
// pod-recreation regression fixed in 9ed80bef (#537): appendInputIdempotent
// used to submit to the bus and write NOTHING to the record at all — not
// even conditionally — so state.Mutate's own write was never reached and
// the conversation reconciler's record-watch feed (internal/controller/
// feed.go) never fired to notice a parent with no pod running. LastActivity
// is now touched on every call, which both forces the write and is the
// reconciler's own idle-window origin.
func TestAppendMemberResultTouchesTheParentsLastActivity(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), parent)
	if recOf(t, r.Conversations, parent.Name).Budget != nil {
		t.Fatal("this fixture must start with no budget, or this test proves nothing")
	}

	causedBy := &state.Provenance{Parent: "root-1", Entry: "worker"}
	if err := r.AppendMemberResult(context.Background(), causedBy, "member-1", "member-1", "member:member-1:r1", "the result"); err != nil {
		t.Fatal(err)
	}

	if recOf(t, r.Conversations, "root-1").LastActivity == nil {
		t.Fatal("AppendMemberResult must touch the parent's LastActivity, or the record write is skipped and the reconciler's feed never fires")
	}
}

// getFailingConversations fails every Get, forwarding everything else — a
// read failure distinct from ErrNotFound (which appendInputIdempotent
// treats as a no-op).
type getFailingConversations struct {
	state.Collection[state.ConversationRecord]
}

var errCoordAppendInputGetBoom = errors.New("get boom")

func (getFailingConversations) Get(context.Context, state.Key) (state.ConversationRecord, state.Revision, error) {
	return state.ConversationRecord{}, "", errCoordAppendInputGetBoom
}

// updateFailingConversations fails every Update with a non-ErrConflict
// error, so state.Mutate returns at once instead of retrying.
type updateFailingConversations struct {
	state.Collection[state.ConversationRecord]
}

var errCoordAppendInputUpdateBoom = errors.New("update boom")

func (updateFailingConversations) Update(context.Context, state.Key, state.Revision, state.ConversationRecord) (state.Revision, error) {
	return "", errCoordAppendInputUpdateBoom
}

// submitFailingBus fails every Submit, forwarding everything else.
type submitFailingBus struct{ commandbus.Bus }

var errCoordAppendInputSubmitBoom = errors.New("submit boom")

func (submitFailingBus) Submit(context.Context, commandbus.SubmitRequest) (commandbus.Task, error) {
	return commandbus.Task{}, errCoordAppendInputSubmitBoom
}

// TestAppendInputIdempotentPropagatesAGetFailureOtherThanNotFound covers
// appendInputIdempotent's own read-failure branch: a genuine read error
// (distinct from ErrNotFound, a no-op) must stop the call, never be
// swallowed as though the conversation did not exist.
func TestAppendInputIdempotentPropagatesAGetFailureOtherThanNotFound(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), parent)
	r.Conversations = getFailingConversations{r.Conversations}

	err := r.appendInputIdempotent(context.Background(), "root-1", state.InputItem{ID: "i1"})
	if !errors.Is(err, errCoordAppendInputGetBoom) {
		t.Fatalf("err = %v, want it wrapping the Get failure", err)
	}
}

// TestAppendInputIdempotentPropagatesASubmitFailure covers the bus Submit
// error branch.
func TestAppendInputIdempotentPropagatesASubmitFailure(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), parent)
	r.Bus = submitFailingBus{r.Bus}

	err := r.appendInputIdempotent(context.Background(), "root-1", state.InputItem{ID: "i1"})
	if !errors.Is(err, errCoordAppendInputSubmitBoom) {
		t.Fatalf("err = %v, want it wrapping the Submit failure", err)
	}
}

// TestAppendInputIdempotentPropagatesATouchActivityFailure covers the
// state.Mutate (LastActivity touch) error branch, AFTER a successful
// submit — the submit is not retried or undone, exactly as the design's
// own idempotent-by-commandID submit makes a later resubmit safe.
func TestAppendInputIdempotentPropagatesATouchActivityFailure(t *testing.T) {
	parent := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), parent)
	r.Conversations = updateFailingConversations{r.Conversations}

	err := r.appendInputIdempotent(context.Background(), "root-1", state.InputItem{ID: "i1"})
	if !errors.Is(err, errCoordAppendInputUpdateBoom) {
		t.Fatalf("err = %v, want it wrapping the touch-activity failure", err)
	}
	if n := len(queuedInputs(t, r.Bus, "root-1")); n != 1 {
		t.Fatalf("the submit itself must still have gone through, got %d queued inputs", n)
	}
}

func TestInvokeMemberFailsWhenTheCallersOwnCoordinatorIsMissing(t *testing.T) {
	caller := coordinatorRoot("root-1", "co-missing")
	r, _ := coordFixture(t, caller) // no Coordinator object exists for "co-missing"

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "task"); err == nil {
		t.Fatal("want an error when the caller's own Coordinator does not exist")
	}
}

// The cycle guard walks coordinatorChain, which itself walks causedBy — a
// parent that no longer exists must surface as an error rather than a
// (wrong) empty chain.
func TestInvokeMemberPropagatesABrokenAncestryChain(t *testing.T) {
	coA := testCoordinator("co-a", agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "nested", Description: "delegates", CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: "co-b"},
	})
	coB := testCoordinator("co-b")
	caller := &agentopsv1alpha1.Conversation{}
	caller.Name, caller.Namespace = "member-1", testNS
	caller.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-a"}
	caller.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "missing-parent", Entry: "x"}
	r, _ := coordFixture(t, coA, coB, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "nested", "task"); err == nil {
		t.Fatal("want an error when the caller's ancestry chain is broken")
	}
}

// findReusableMember's reuse rule excludes a Closed conversation even when its
// correlationId and (parent, entry) match — a stale closed member must never
// be reattached to.
func TestInvokeMemberIgnoresAClosedMemberWithTheSameCorrelationID(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	closedMember := &agentopsv1alpha1.Conversation{}
	closedMember.Name, closedMember.Namespace = "old-member", testNS
	closedMember.Spec.CorrelationID = "invoke:worker"
	closedMember.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: caller.Name, Entry: "worker"}
	closedMember.Status.Phase = agentopsv1alpha1.ConversationClosed

	r, _ := coordFixture(t, co, caller, closedMember, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))

	result, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "new task")
	if err != nil {
		t.Fatalf("InvokeMember: %v", err)
	}
	if !result.Created || result.Member == closedMember.Name {
		t.Fatalf("a closed member with the same correlationId must not be reused, got %+v", result)
	}
}

// member-workspace-sharing design D2 — resolveWorkspaceSharing, the owner
// resolution createMember runs on every invoke. ONE HOP: a member that
// shares its parent's own tree, since the parent is not itself sharing.
func TestCreateMemberSharedOneHopMountsTheCallersOwnClaim(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	caller.Spec.WorkspaceClaimName = "ws-root"
	r, _ := coordFixture(t, co, caller, testCapability("cap-backend", "profile-backend"), testProfile("profile-backend"))

	result, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "backend", "edit it")
	if err != nil {
		t.Fatalf("InvokeMember: %v", err)
	}
	member := recOf(t, r.Conversations, result.Member)
	if member.WorkspaceClaimName != "ws-root" {
		t.Fatalf("a shared member must mount the owner's (here, the caller's own) claim, got %q", member.WorkspaceClaimName)
	}
	if member.WorkspaceOwnerID != "root-1" {
		t.Fatalf("a one-hop share must record the caller as the owner, got %q", member.WorkspaceOwnerID)
	}
}

// A chain of sharing members has ONE owner (design D2): a member of a
// sharing member resolves to its PARENT's already-resolved owner, never to
// its parent — flattened as it is built, no walk needed.
func TestCreateMemberSharedChainFlattensToTheGrandparent(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "grandchild", Description: "a second hop of sharing",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-grandchild"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
	}
	co := testCoordinator("co-a", entry)
	grandparent := coordinatorRoot("root-1", "co-a")
	grandparent.Spec.WorkspaceClaimName = "ws-grand"
	// parent already shares the grandparent's tree — exactly what its own
	// creation would have recorded, had this test run that invoke too.
	parent := causedMember("member-1", grandparent.Name, "child")
	parent.Spec.WorkspaceClaimName = "ws-grand"
	parent.Spec.WorkspaceOwnerID = "root-1"
	r, _ := coordFixture(t, co, grandparent, parent,
		testCapability("cap-grandchild", "profile-grandchild"), testProfile("profile-grandchild"))

	result, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, parent.Name), "grandchild", "go deeper")
	if err != nil {
		t.Fatalf("InvokeMember: %v", err)
	}
	member := recOf(t, r.Conversations, result.Member)
	if member.WorkspaceOwnerID != "root-1" {
		t.Fatalf("a chain of sharing members must resolve to the GRANDPARENT, never the parent, got owner %q", member.WorkspaceOwnerID)
	}
	if member.WorkspaceClaimName != "ws-grand" {
		t.Fatalf("the grandchild must mount the grandparent's claim, got %q", member.WorkspaceClaimName)
	}
}

// The default, `workspace: own`, is unaffected by sharing: the member's own
// capability's claim is mounted, and the caller's own claim (even when set)
// is never consulted.
func TestCreateMemberOwnEntryIgnoresTheCallersClaim(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "reviewer", Description: "reads and comments, never edits",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-reviewer"},
		// Workspace left at its default ("own") — the field under test.
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	caller.Spec.WorkspaceClaimName = "ws-root"
	reviewerCap := testCapability("cap-reviewer", "profile-reviewer")
	reviewerCap.Spec.Persistence = &agentopsv1alpha1.PipelinePersistence{
		Workspace: &agentopsv1alpha1.PersistenceBinding{ClaimName: "ws-own"},
	}
	r, _ := coordFixture(t, co, caller, reviewerCap, testProfile("profile-reviewer"))

	result, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "reviewer", "look")
	if err != nil {
		t.Fatalf("InvokeMember: %v", err)
	}
	member := recOf(t, r.Conversations, result.Member)
	if member.WorkspaceOwnerID != "" {
		t.Fatalf("an own entry must be its own owner, absent reading as itself, got %q", member.WorkspaceOwnerID)
	}
	if member.WorkspaceClaimName != "ws-own" {
		t.Fatalf("an own entry must mount its OWN capability's claim, not the caller's, got %q", member.WorkspaceClaimName)
	}
}

// member-workspace-sharing design D3, the invoke-time refusal: a `shared`
// entry whose resolved owner has no workspace claim is refused naming the
// entry, and creates no conversation. This is D3's second refusal point —
// the Coordinator's own readiness (internal/controller.sharedWorkspaceProblems)
// is the first and catches the common case before any slot is spent.
func TestInvokeMemberRefusesSharedWhenTheOwnerHasNoWorkspaceClaim(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	// No WorkspaceClaimName on the caller: an ephemeral per-pod volume,
	// which cannot be shared.
	r, c := coordFixture(t, co, caller, testCapability("cap-backend", "profile-backend"), testProfile("profile-backend"))

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "backend", "edit it"); err == nil {
		t.Fatal("want a refusal when the owner resolves no workspace claim")
	} else if !strings.Contains(err.Error(), "agents[backend]") || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("the refusal must name the entry and the reason, got %v", err)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	for _, conv := range list.Items {
		if conv.Name != caller.Name {
			t.Fatalf("no conversation must be created for the refused invoke, found %s", conv.Name)
		}
	}
}

// The same refusal, reached through a NESTED Coordinator entry (D3: "This
// covers an owner reached through a nested Coordinator") — the owner is
// only known at invoke time here, since readiness checks the OUTER
// Coordinator's own root, never the nested one the entry names.
func TestInvokeMemberRefusesSharedNestedCoordinatorWhenOwnerHasNoClaim(t *testing.T) {
	coB := testCoordinator("co-b")
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "nested", Description: "delegates to another coordinator, sharing the tree",
		CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: "co-b"},
		Workspace:      agentopsv1alpha1.WorkspaceShared,
	}
	coA := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	// No WorkspaceClaimName on the caller: nothing for the nested member to share.
	r, c := coordFixture(t, coA, coB, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "nested", "go"); err == nil {
		t.Fatal("want a refusal when the shared owner resolves no workspace claim")
	} else if !strings.Contains(err.Error(), "agents[nested]") {
		t.Fatalf("the refusal must name the entry, got %v", err)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	for _, conv := range list.Items {
		if conv.Spec.CoordinatorRef != nil && conv.Spec.CoordinatorRef.Name == "co-b" {
			t.Fatalf("no conversation must be created for the refused nested member, found %s", conv.Name)
		}
	}
}

// resolveWorkspaceSharing's owner lookup (design D2) can itself fail: a
// caller recording a WorkspaceOwnerID that no live conversation carries
// (the owner's record vanished, or the id is simply wrong) must refuse the
// invoke naming the entry and wrapping the lookup failure, not create a
// member against an owner it never actually read.
func TestInvokeMemberRefusesSharedWhenTheOwnerCannotBeFetched(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	// A recorded owner id that resolves to no live conversation — ownerID !=
	// caller.ID, so resolveWorkspaceSharing must call conversationByID and
	// get state.ErrNotFound back.
	caller.Spec.WorkspaceOwnerID = "ghost-owner-id"
	r, c := coordFixture(t, co, caller, testCapability("cap-backend", "profile-backend"), testProfile("profile-backend"))

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "backend", "edit it"); err == nil {
		t.Fatal("want a refusal when the recorded owner cannot be fetched")
	} else if !strings.Contains(err.Error(), "agents[backend]") || !strings.Contains(err.Error(), "resolve owner") {
		t.Fatalf("the refusal must name the entry and the resolve-owner step, got %v", err)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	for _, conv := range list.Items {
		if conv.Name != caller.Name {
			t.Fatalf("no conversation must be created for the refused invoke, found %s", conv.Name)
		}
	}
}

// member-workspace-sharing / coordinator-model D10: refs are snapshotted at
// creation, never re-resolved. An attach to a live member must keep its
// recorded WorkspaceOwnerID/RepoContext even after the Coordinator's own
// entry is edited — createMember runs ONCE, at creation, and an attach never
// calls it again.
func TestInvokeMemberAttachKeepsRecordedWorkspaceSharingAfterTheEntryChanges(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
		RepoContext:   agentopsv1alpha1.RepoContextOmit,
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	caller.Spec.WorkspaceClaimName = "ws-root"
	r, c := coordFixture(t, co, caller, testCapability("cap-backend", "profile-backend"), testProfile("profile-backend"))

	first, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "backend", "first task")
	if err != nil {
		t.Fatalf("first invoke: %v", err)
	}
	firstMember := recOf(t, r.Conversations, first.Member)
	if firstMember.WorkspaceOwnerID == "" || firstMember.RepoContext != agentopsv1alpha1.RepoContextOmit {
		t.Fatalf("the member must snapshot sharing and repoContext at creation, got %+v", firstMember)
	}

	// The Coordinator's own entry is re-wired to own/load AFTER the member
	// exists (member-workspace-sharing: "The owner SHALL NOT be resolved
	// again... A later edit... SHALL NOT move an existing member").
	var gotCo agentopsv1alpha1.Coordinator
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "co-a"}, &gotCo); err != nil {
		t.Fatal(err)
	}
	gotCo.Spec.Agents[0].Workspace = agentopsv1alpha1.WorkspaceOwn
	gotCo.Spec.Agents[0].RepoContext = agentopsv1alpha1.RepoContextLoad
	if err := c.Update(context.Background(), &gotCo); err != nil {
		t.Fatal(err)
	}

	second, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "backend", "second task")
	if err != nil {
		t.Fatalf("second invoke: %v", err)
	}
	if second.Member != first.Member {
		t.Fatalf("the second invoke must attach to the SAME live member, got %s vs %s", second.Member, first.Member)
	}
	secondMember := recOf(t, r.Conversations, second.Member)
	if secondMember.WorkspaceOwnerID != firstMember.WorkspaceOwnerID || secondMember.WorkspaceClaimName != firstMember.WorkspaceClaimName {
		t.Fatalf("an attach must never re-resolve workspace sharing, got %+v, want it unchanged from %+v", secondMember, firstMember)
	}
	if secondMember.RepoContext != agentopsv1alpha1.RepoContextOmit {
		t.Fatalf("an attach must keep the member's own recorded repoContext, got %q", secondMember.RepoContext)
	}
}

func TestInvokeMemberFailsWhenTheCapabilityIsMissing(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "does-not-exist"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, co, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "task"); err == nil {
		t.Fatal("want an error when the entry's capabilityRef does not exist")
	}
}

func TestInvokeMemberFailsWhenTheNestedCoordinatorIsMissing(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "nested", Description: "delegates", CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: "does-not-exist"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, co, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "nested", "task"); err == nil {
		t.Fatal("want an error when the entry's coordinatorRef does not exist")
	}
}

func TestInvokeMemberFailsWhenTheNestedCoordinatorsOwnCapabilityIsMissing(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "nested", Description: "delegates", CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: "co-b"},
	}
	coA := testCoordinator("co-a", entry)
	coB := testCoordinator("co-b")
	coB.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: "does-not-exist"}
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, coA, coB, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "nested", "task"); err == nil {
		t.Fatal("want an error when the nested coordinator's own capability cannot be resolved")
	}
}

func TestInvokeMemberFailsWhenTheEntryNamesNeitherRef(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{Name: "bare", Description: "names nothing"}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, co, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "bare", "task"); err == nil {
		t.Fatal("want an error when the entry names neither a capabilityRef nor a coordinatorRef")
	}
}

// memberTitle: a blank task titles the member from its entry alone.
func TestInvokeMemberTitlesAMemberFromItsEntryWhenTaskIsBlank(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	r, c := coordFixture(t, co, caller, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))

	result, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "   ")
	if err != nil {
		t.Fatalf("InvokeMember: %v", err)
	}
	var member agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: result.Member}, &member); err != nil {
		t.Fatal(err)
	}
	if member.Spec.Title != "🤝 worker" {
		t.Fatalf("a blank task must title the member from its entry alone, got %q", member.Spec.Title)
	}
}

// memberTitle: a long title is kept WHOLE. Length limits belong to the
// channel that knows them (Telegram's own 128-char topic-name cap in
// channels/telegram/telegram.go), never the manager — a 60-rune cut here
// used to leak that one transport's limit into every channel and the
// console's own views, cutting an alert's title mid-word.
func TestInvokeMemberKeepsALongTitleWhole(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	r, c := coordFixture(t, co, caller, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))

	longTask := strings.Repeat("word ", 30)
	result, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", longTask)
	if err != nil {
		t.Fatalf("InvokeMember: %v", err)
	}
	var member agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: result.Member}, &member); err != nil {
		t.Fatal(err)
	}
	want := "🤝 worker: " + strings.TrimSpace(longTask)
	if member.Spec.Title != want {
		t.Fatalf("a long title must be kept whole, got %q, want %q", member.Spec.Title, want)
	}
}

func TestAppendMemberResultSkipsNilOrSelfReferencingProvenance(t *testing.T) {
	r, _ := coordFixture(t)

	if err := r.AppendMemberResult(context.Background(), nil, "member-1", "member-1", "id-1", "result"); err != nil {
		t.Fatalf("a nil provenance must be a no-op, got %v", err)
	}
	self := &state.Provenance{Parent: "member-1", Entry: "worker"}
	if err := r.AppendMemberResult(context.Background(), self, "member-1", "member-1", "id-2", "result"); err != nil {
		t.Fatalf("a self-referencing provenance must be a no-op, got %v", err)
	}
}

func TestAppendMemberResultIgnoresAMissingParent(t *testing.T) {
	r, _ := coordFixture(t)

	err := r.AppendMemberResult(context.Background(),
		&state.Provenance{Parent: "does-not-exist", Entry: "worker"}, "member-1", "member-1", "id-1", "result")
	if err != nil {
		t.Fatalf("a missing parent must be ignored, not error, got %v", err)
	}
}

// A target a finalizer is still holding is not a live match (design
// conversation-identity, Decision 5) — already departing, so a coordinated
// close on it is a no-op, same as a target already gone.
func TestCloseCoordinatedTargetMarkedForDeletionIsANoOp(t *testing.T) {
	caller := coordinatorRoot("root-1", "co-a")
	target := &agentopsv1alpha1.Conversation{}
	target.Name, target.Namespace = "member-1", testNS
	target.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	target.Finalizers = []string{"test/hold"}
	now := metav1.Now()
	target.DeletionTimestamp = &now
	r, c := coordFixture(t, testCoordinator("co-a"), caller, target)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, caller.Name), "member-1", "reason"); err != nil {
		t.Fatalf("a deletion-marked target must be a no-op, not error, got %v", err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "member-1"}, &got)
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("a deletion-marked target must not be stamped Closed by a close racing its own delete")
	}
}

func TestCloseCoordinatedIgnoresAMissingTarget(t *testing.T) {
	caller := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, testCoordinator("co-a"), caller)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, caller.Name), "does-not-exist", "reason"); err != nil {
		t.Fatalf("a missing target must be ignored, not error, got %v", err)
	}
}

// cascadeCloseMembers must skip a member already Closed, and a member whose
// causedBy LABEL names the parent while its own SPEC disagrees — the label is
// a hint, the field is the fact.
func TestCloseCoordinatedCascadeSkipsClosedAndStaleLabelMembers(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	root.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	alreadyClosed := &agentopsv1alpha1.Conversation{}
	alreadyClosed.Name, alreadyClosed.Namespace = "closed-member", testNS
	alreadyClosed.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: root.Name}
	alreadyClosed.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "worker"}
	alreadyClosed.Status.Phase = agentopsv1alpha1.ConversationClosed

	staleLabel := &agentopsv1alpha1.Conversation{}
	staleLabel.Name, staleLabel.Namespace = "stale-member", testNS
	staleLabel.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: root.Name}
	staleLabel.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "someone-else", Entry: "worker"}

	r, c := coordFixture(t, testCoordinator("co-a"), root, alreadyClosed, staleLabel)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, root.Name), root.Name, "wrapping up"); err != nil {
		t.Fatal(err)
	}
	var gotStale agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: staleLabel.Name}, &gotStale)
	if gotStale.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("a member whose causedBy field disagrees with its label must not be closed")
	}
}

func TestCloseCoordinatedSelfIsANoOpWhenAlreadyClosed(t *testing.T) {
	caller := coordinatorRoot("root-1", "co-a")
	caller.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	caller.Status.Phase = agentopsv1alpha1.ConversationClosed
	caller.Status.CloseReason = "already done"
	r, c := coordFixture(t, testCoordinator("co-a"), caller)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, caller.Name), "root-1", "a new reason"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "root-1"}, &got)
	if got.Status.CloseReason != "already done" {
		t.Fatalf("closing an already-closed conversation must not overwrite its reason, got %q", got.Status.CloseReason)
	}
}

func TestCloseCoordinatedEnqueuesAFarewellOnEveryBoundThread(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	root.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	root.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-1"}}
	root.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "chan-1", ThreadID: "t1"}}
	r, _ := coordFixture(t, testCoordinator("co-a"), root, nsChannel("chan-1", "telegram"))

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, root.Name), root.Name, "wrapping up"); err != nil {
		t.Fatal(err)
	}
}

func TestCloseCoordinatedTruncatesALongReason(t *testing.T) {
	caller := coordinatorRoot("root-1", "co-a")
	caller.Spec.Signal = &agentopsv1alpha1.SignalProvenance{SourceRef: &agentopsv1alpha1.ObjectRef{Name: "alerts"}}
	r, c := coordFixture(t, testCoordinator("co-a"), caller)
	long := strings.Repeat("x", agentopsv1alpha1.MaxCloseReason+50)

	if err := r.CloseCoordinated(context.Background(), recOf(t, r.Conversations, caller.Name), "root-1", long); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "root-1"}, &got)
	if len(got.Status.CloseReason) != agentopsv1alpha1.MaxCloseReason {
		t.Fatalf("a close reason over the bound must be truncated, got length %d", len(got.Status.CloseReason))
	}
}

func TestEscalateUncausedRootIsANoOpWhenAlreadyEscalated(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	root.Spec.EscalationChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "ops-desk"}}
	r, c := coordFixture(t, testCoordinator("co-a"), root, nsChannel("ops-desk", "telegram"))

	if err := r.Escalate(context.Background(), recOf(t, r.Conversations, root.Name), "first digest"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: root.Name}, &got)

	if err := r.Escalate(context.Background(), recOf(t, r.Conversations, got.Name), "second digest"); err != nil {
		t.Fatal(err)
	}
	var second agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: root.Name}, &second)
	if second.Status.EscalationMessage != "first digest" {
		t.Fatalf("escalating an already-escalated conversation must not replay the digest, got %q", second.Status.EscalationMessage)
	}
}

func TestCoordinatorChainCollectsTheCallersOwnAndEveryAncestor(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", testNS
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "to-b"}
	member.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-b"}

	r, _ := coordFixture(t, root, member)
	chain, err := r.coordinatorChain(context.Background(), recOf(t, r.Conversations, member.Name))
	if err != nil {
		t.Fatal(err)
	}
	if !chain["co-b"] || !chain["co-a"] {
		t.Fatalf("chain must hold the caller's own coordinator and every ancestor's, got %v", chain)
	}
}

func TestCoordinatorAgentsReturnsTheCallersOwnEntries(t *testing.T) {
	co := testCoordinator("co-a",
		agentopsv1alpha1.CoordinatorAgentEntry{Name: "worker", Description: "does it", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"}},
	)
	root := coordinatorRoot("root-1", "co-a")
	r, _ := coordFixture(t, co, root)

	entries, err := r.CoordinatorAgents(context.Background(), recOf(t, r.Conversations, root.Name))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "worker" {
		t.Fatalf("want the single worker entry, got %+v", entries)
	}
}

func TestCoordinatorAgentsFailsWhenTheCallerIsNotACoordinatorRoot(t *testing.T) {
	notARoot := &agentopsv1alpha1.Conversation{}
	notARoot.Name, notARoot.Namespace = "plain-1", testNS
	r, _ := coordFixture(t, notARoot)

	if _, err := r.CoordinatorAgents(context.Background(), recOf(t, r.Conversations, notARoot.Name)); err != ErrNotCoordinatorRoot {
		t.Fatalf("want ErrNotCoordinatorRoot, got %v", err)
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

// causedByAncestry resolves each ancestor by conversationByID
// (state.ByID), never Get-by-name (conversation-identity Decision 6) — a
// store that cannot be listed must fail the whole walk rather than silently
// stopping short, so ResolveActingCoordinator propagates the read failure
// verbatim instead of answering "acts for no Coordinator".
func TestResolveActingCoordinatorPropagatesAnUnreadableAncestry(t *testing.T) {
	r, _ := coordFixture(t, testCoordinator("co-a"))
	r.Conversations = unreadableConversations{r.Conversations}

	member := &state.ConversationRecord{
		Name:     "member-1",
		CausedBy: &state.Provenance{Parent: "root-1-id", Entry: "worker"},
	}
	if _, err := r.ResolveActingCoordinator(context.Background(), member); !errors.Is(err, errNotReady) {
		t.Fatalf("want the store's own read failure to propagate, got %v", err)
	}
}

// A close that lands after InvokeMember's first read of the caller and before
// the member exists must not leave an open member under a closed ancestor. The
// re-read after creation sees the close and closes the member.
func TestInvokeMemberClosesTheMemberWhenTheCallerClosedMeanwhile(t *testing.T) {
	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	co := testCoordinator("co-a", entry)
	caller := coordinatorRoot("root-1", "co-a")
	var closeCaller func()
	r, c := coordFixtureIntercepting(t, interceptor.Funcs{
		Create: func(ctx context.Context, cli client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			err := cli.Create(ctx, obj, opts...)
			if _, isConv := obj.(*agentopsv1alpha1.Conversation); isConv && obj.GetName() != "root-1" && closeCaller != nil {
				closeCaller()
			}
			return err
		},
	}, co, caller, testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"))
	closeCaller = func() {
		var cur agentopsv1alpha1.Conversation
		if err := c.Get(context.Background(), client.ObjectKey{Namespace: testNS, Name: "root-1"}, &cur); err != nil {
			t.Fatal(err)
		}
		cur.Status.Phase = agentopsv1alpha1.ConversationClosed
		cur.Status.CloseReason = "resolved: done"
		if err := c.Status().Update(context.Background(), &cur); err != nil {
			t.Fatal(err)
		}
	}

	_, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "task")
	if err != ErrCallerClosed {
		t.Fatalf("want ErrCallerClosed, got %v", err)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list, client.InNamespace(testNS)); err != nil {
		t.Fatal(err)
	}
	for i := range list.Items {
		m := &list.Items[i]
		if m.Name == "root-1" {
			continue
		}
		if m.Status.Phase != agentopsv1alpha1.ConversationClosed || m.Status.CloseReason != "resolved: done" {
			t.Fatalf("member %s must be closed with the caller's reason, phase=%s reason=%q", m.Name, m.Status.Phase, m.Status.CloseReason)
		}
	}
}

// Closed is inert. A closed caller creates no member, so the second sweep a
// cascading close makes after the ancestor closes is the last word.
func TestInvokeMemberRefusesAClosedCaller(t *testing.T) {
	co := testCoordinator("co-a")
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Phase = agentopsv1alpha1.ConversationClosed
	r, _ := coordFixture(t, co, caller)

	if _, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "triage", "task"); err != ErrCallerClosed {
		t.Fatalf("want ErrCallerClosed, got %v", err)
	}
}

func twoEntryCoordinator() (*agentopsv1alpha1.Coordinator, []client.Object) {
	worker := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "worker", Description: "does the work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-worker"},
	}
	other := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "other", Description: "does other work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-other"},
	}
	return testCoordinator("co-a", worker, other), []client.Object{
		testCapability("cap-worker", "profile-worker"), testProfile("profile-worker"),
		testCapability("cap-other", "profile-other"), testProfile("profile-other"),
	}
}

func TestInvokeMemberRefusesPastMaxParallelMembersAndKeepsTheCallerOpen(t *testing.T) {
	co, extra := twoEntryCoordinator()
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxParallelMembers: 1}
	r, c := coordFixture(t, append([]client.Object{co, caller}, extra...)...)
	ctx := context.Background()

	if _, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "worker", "first"); err != nil {
		t.Fatalf("the first member is within the cap: %v", err)
	}
	_, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "other", "second")
	if !errors.Is(err, ErrMaxParallelMembers) {
		t.Fatalf("a second working member must be refused with ErrMaxParallelMembers, got %v", err)
	}
	got := closedConversation(t, c, caller.Name)
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed || got.Status.EscalatedAt != nil {
		t.Fatal("a parallelism refusal is retryable: the caller must neither close nor escalate")
	}
	var members agentopsv1alpha1.ConversationList
	if err := c.List(ctx, &members); err != nil {
		t.Fatal(err)
	}
	for _, m := range members.Items {
		if m.Spec.CausedBy != nil && m.Spec.CausedBy.Entry == "other" {
			t.Fatalf("the refused invoke must create no member, found %s", m.Name)
		}
	}
}

func TestInvokeMemberRetasksAWorkingMemberAtTheParallelCap(t *testing.T) {
	co, extra := twoEntryCoordinator()
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxParallelMembers: 1}
	r, _ := coordFixture(t, append([]client.Object{co, caller}, extra...)...)
	ctx := context.Background()

	first, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "worker", "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "worker", "more")
	if err != nil {
		t.Fatalf("re-tasking the member that is already working adds no parallelism, got %v", err)
	}
	if second.Member != first.Member || second.Created {
		t.Fatalf("want the same member re-tasked, got %+v", second)
	}
}

func TestInvokeMemberDoesNotCountAnIdleMemberAgainstTheParallelCap(t *testing.T) {
	co, extra := twoEntryCoordinator()
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxParallelMembers: 1}
	r, _ := coordFixture(t, append([]client.Object{co, caller}, extra...)...)
	ctx := context.Background()

	if _, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "worker", "first"); err != nil {
		t.Fatal(err)
	}
	// The member reported: its queued input is claimed and settled, exactly
	// as /work and /work/done would, so nothing of it is left pending or
	// inflight on the bus (design conversation-inputs-on-convoy-queues).
	idle := recOf(t, r.Conversations, caller.Name)
	list, err := r.Conversations.List(ctx, state.ByCausedBy, idle.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("want the one member, got %d, %v", len(list), err)
	}
	claimer, ok := r.Bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatalf("bus %T has no ClaimKey", r.Bus)
	}
	task, err := claimer.ClaimKey(ctx, convinput.Queue, commandbus.Key(list[0].Name), "test")
	if err != nil {
		t.Fatalf("claim the member's queued input: %v", err)
	}
	if err := r.Bus.Settle(ctx, task.UID, task.Lease.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "other", "second"); err != nil {
		t.Fatalf("a member that has reported is not working, got %v", err)
	}
}

// coordParallelismPeekFailingBus fails every Peek — the call
// convinput.Pending makes checking whether a member has a queued-but-
// unclaimed input (design conversation-inputs-on-convoy-queues) — forwarding
// everything else to the real bus it wraps.
type coordParallelismPeekFailingBus struct{ commandbus.Bus }

var errCoordParallelismPeekBoom = errors.New("peek boom")

func (coordParallelismPeekFailingBus) Peek(context.Context, commandbus.Queue, int) ([]commandbus.Task, error) {
	return nil, errCoordParallelismPeekBoom
}

// TestInvokeMemberPropagatesAQueueCheckFailureRetaskingAWorkingMember covers
// refuseSpentParallelism's own target-is-known branch (re-tasking an
// already-invoked entry): a bus outage checking whether that member has a
// queued-but-unclaimed input must fail the invoke, not be read as idle.
func TestInvokeMemberPropagatesAQueueCheckFailureRetaskingAWorkingMember(t *testing.T) {
	co, extra := twoEntryCoordinator()
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxParallelMembers: 1}
	r, _ := coordFixture(t, append([]client.Object{co, caller}, extra...)...)
	ctx := context.Background()

	if _, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "worker", "first"); err != nil {
		t.Fatalf("the first invoke must succeed: %v", err)
	}
	r.Bus = coordParallelismPeekFailingBus{r.Bus}

	_, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "worker", "retask")
	if !errors.Is(err, errCoordParallelismPeekBoom) {
		t.Fatalf("err = %v, want it wrapping the bus's own Peek failure", err)
	}
}

// TestInvokeMemberPropagatesAQueueCheckFailureWalkingTheCallersOtherMembers
// covers refuseSpentParallelism's OTHER branch: invoking a fresh entry with
// no reusable member of its own still has to walk every OTHER member of the
// caller to count how many are working, and a bus outage there must fail
// the invoke too.
func TestInvokeMemberPropagatesAQueueCheckFailureWalkingTheCallersOtherMembers(t *testing.T) {
	co, extra := twoEntryCoordinator()
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxParallelMembers: 2}
	r, _ := coordFixture(t, append([]client.Object{co, caller}, extra...)...)
	ctx := context.Background()

	if _, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "worker", "first"); err != nil {
		t.Fatalf("the first invoke must succeed: %v", err)
	}
	r.Bus = coordParallelismPeekFailingBus{r.Bus}

	_, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), "other", "second")
	if !errors.Is(err, errCoordParallelismPeekBoom) {
		t.Fatalf("err = %v, want it wrapping the bus's own Peek failure", err)
	}
}

// TestMemberIsWorkingTreatsAnInflightRecordAsWorking covers memberIsWorking's
// own dispatch.NeedsWorker branch directly: a member with a run inflight is
// working whether or not the bus is ever consulted.
func TestMemberIsWorkingTreatsAnInflightRecordAsWorking(t *testing.T) {
	r := &Router{}
	m := &state.ConversationRecord{Name: "member-1", Inflight: &state.InflightRun{RunID: "run-1"}}

	working, err := r.memberIsWorking(context.Background(), m)
	if err != nil {
		t.Fatalf("memberIsWorking: %v", err)
	}
	if !working {
		t.Fatal("a member with a run inflight must count as working")
	}
}

func TestInvokeMemberIsUnboundedWhenMaxParallelMembersIsUnset(t *testing.T) {
	co, extra := twoEntryCoordinator()
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{}
	r, _ := coordFixture(t, append([]client.Object{co, caller}, extra...)...)
	ctx := context.Background()
	for _, agent := range []string{"worker", "other"} {
		if _, err := r.InvokeMember(ctx, recOf(t, r.Conversations, caller.Name), agent, "task"); err != nil {
			t.Fatalf("unset means unlimited, %s refused: %v", agent, err)
		}
	}
}

func TestInvokeMemberSnapshotsMaxMemberTurnsOntoTheMember(t *testing.T) {
	co, extra := twoEntryCoordinator()
	caller := coordinatorRoot("root-1", "co-a")
	caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxMemberTurns: 7}
	r, c := coordFixture(t, append([]client.Object{co, caller}, extra...)...)

	res, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "task")
	if err != nil {
		t.Fatal(err)
	}
	if got := closedConversation(t, c, res.Member); got.Spec.TurnLimit != 7 {
		t.Fatalf("the member must carry the caller's maxMemberTurns as its turnLimit, got %d", got.Spec.TurnLimit)
	}
}

func TestInvokeMemberLeavesTurnLimitUnsetWithoutMaxMemberTurns(t *testing.T) {
	co, extra := twoEntryCoordinator()
	caller := coordinatorRoot("root-1", "co-a")
	r, c := coordFixture(t, append([]client.Object{co, caller}, extra...)...)

	res, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "task")
	if err != nil {
		t.Fatal(err)
	}
	if got := closedConversation(t, c, res.Member); got.Spec.TurnLimit != 0 {
		t.Fatalf("no maxMemberTurns means no turnLimit, got %d", got.Spec.TurnLimit)
	}
}

func TestInvokeMemberTakesTheLowerOfTheCapabilitysAndTheCoordinatorsTurnLimit(t *testing.T) {
	cases := []struct {
		name            string
		capability, max int32
		want            int32
	}{
		{"capability alone", 6, 0, 6},
		{"coordinator alone", 0, 7, 7},
		{"capability lower", 3, 7, 3},
		{"coordinator lower", 9, 7, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			co, extra := twoEntryCoordinator()
			for _, o := range extra {
				if cp, ok := o.(*agentopsv1alpha1.AgentCapability); ok && cp.Name == "cap-worker" {
					cp.Spec.MaxTurnsPerRun = tc.capability
				}
			}
			caller := coordinatorRoot("root-1", "co-a")
			caller.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxMemberTurns: tc.max}
			r, c := coordFixture(t, append([]client.Object{co, caller}, extra...)...)
			res, err := r.InvokeMember(context.Background(), recOf(t, r.Conversations, caller.Name), "worker", "task")
			if err != nil {
				t.Fatal(err)
			}
			if got := closedConversation(t, c, res.Member); got.Spec.TurnLimit != tc.want {
				t.Fatalf("turnLimit = %d, want %d", got.Spec.TurnLimit, tc.want)
			}
		})
	}
}

// A person's message is a root input: it opens a fresh budget window, so turns
// restart, the deadline moves and the next budget edge escalates again. The
// lifetime agent count is never reset.
func TestARootInputResetsTheBudgetAndLetsItEscalateAgain(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	old := metav1.NewTime(time.Now().Add(-40 * time.Hour))
	escalated := metav1.NewTime(time.Now().Add(-39 * time.Hour))
	root.Status.EscalatedAt = &escalated
	root.Status.EscalationMessage = "first"
	root.Status.Budget = &agentopsv1alpha1.ConversationBudget{
		MaxTurns: 10, Turns: 10, AgentsInvoked: 4, Deadline: &old, DeadlineWindowSeconds: 7200,
	}
	r, _ := coordFixture(t, testCoordinator("co-a"), root)
	ctx := context.Background()

	// Inside the window that already escalated, a second digest is dropped.
	if err := r.EscalateBudgetExceeded(ctx, recOf(t, r.Conversations, "root-1"), "second"); err != nil {
		t.Fatal(err)
	}
	if got := recOf(t, r.Conversations, "root-1"); got.EscalationMessage != "first" {
		t.Fatalf("an escalated root escalates once per window, got %q", got.EscalationMessage)
	}

	if err := r.appendInput(ctx, recOf(t, r.Conversations, "root-1"), state.InputItem{ID: "in-1", Type: state.InputReply, Payload: "go on"}); err != nil {
		t.Fatal(err)
	}
	got := recOf(t, r.Conversations, "root-1")
	if got.Budget.Turns != 0 || got.Budget.AgentsInvoked != 4 {
		t.Fatalf("turns reset, agentsInvoked kept: %+v", got.Budget)
	}
	if !got.Budget.Deadline.After(time.Now().Add(time.Hour)) {
		t.Fatalf("the deadline must move to now + window, got %v", got.Budget.Deadline)
	}

	if err := r.EscalateBudgetExceeded(ctx, recOf(t, r.Conversations, "root-1"), "third"); err != nil {
		t.Fatal(err)
	}
	if got := recOf(t, r.Conversations, "root-1"); got.EscalationMessage != "third" || got.Phase == state.PhaseClosed {
		t.Fatalf("after a root input the next budget edge escalates again and closes nothing, got %q phase %s", got.EscalationMessage, got.Phase)
	}
}

// A budget edge never closes the members of the root it escalates.
func TestEscalateBudgetExceededLeavesMembersOpen(t *testing.T) {
	root := coordinatorRoot("root-1", "co-a")
	root.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxTurns: 1, Turns: 1}
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", testNS
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	r, c := coordFixture(t, testCoordinator("co-a"), root, member)

	if err := r.EscalateBudgetExceeded(context.Background(), recOf(t, r.Conversations, "root-1"), "digest"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "member-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("a budget edge must leave the member open")
	}
}
