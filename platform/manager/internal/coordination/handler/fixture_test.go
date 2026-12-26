package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandbusmemory "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/peers"
)

const testNS = "agent-ops"

// The refusals and result shapes the verbs answer with, under the names the
// tests were written against.
var (
	ErrNotCoordinatorRoot   = contract.ErrNotCoordinatorRoot
	ErrUnknownAgent         = contract.ErrUnknownAgent
	ErrCoordinatorCycle     = contract.ErrCoordinatorCycle
	ErrMaxAgents            = contract.ErrMaxAgents
	ErrMaxParallelMembers   = contract.ErrMaxParallelMembers
	ErrOutOfScope           = contract.ErrOutOfScope
	ErrOutOfSubtree         = contract.ErrOutOfSubtree
	ErrCannotCloseHumanRoot = contract.ErrCannotCloseHumanRoot
	ErrNoCoordinatorScope   = contract.ErrNoCoordinatorScope
	ErrCallerClosed         = contract.ErrCallerClosed
)

type (
	InvokeResult      = contract.MemberInvoked
	OpenRoot          = contract.OpenRoot
	ActingCoordinator = domain.Acting
)

func closeTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := agentopsv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

// assignUIDs gives every pre-seeded fixture a UID derived from its own Name
// when it carries none — the fake client, unlike a real apiserver, never mints
// one for an object seeded through WithObjects. A test that DOES care about the
// distinction sets a distinct UID itself, which this never overrides.
func assignUIDs(objs []client.Object) {
	for _, o := range objs {
		if o.GetUID() == "" {
			o.SetUID(types.UID(o.GetName()))
		}
	}
}

func newTestStore(c client.WithWatch) state.Collection[state.ConversationRecord] {
	coll, err := kube.Open(c, testNS, kube.ConversationLayout())
	if err != nil {
		panic(err)
	}
	return coll
}

func newTestRuns(c client.WithWatch) state.Appended[state.ConversationRecord, state.Run] {
	runs, err := kube.OpenAppended(c, testNS, kube.RunsLayout())
	if err != nil {
		panic(err)
	}
	return runs
}

func newTestBlobs(c client.WithWatch) state.Blobs { return kube.OpenBlobs(c, testNS) }

// recOf reads the record a test seeded under name, failing the test when the
// store does not hold it.
func recOf(t *testing.T, s state.Collection[state.ConversationRecord], name string) *state.ConversationRecord {
	t.Helper()
	rec, _, err := s.Get(t.Context(), state.Key(name))
	if err != nil {
		t.Fatalf("read record %q: %v", name, err)
	}
	return &rec
}

// crRec is the record view of a Conversation CR a test built in memory.
func crRec(c *agentopsv1alpha1.Conversation) *state.ConversationRecord {
	if c == nil {
		return nil
	}
	rec := &state.ConversationRecord{Name: c.Name, ID: string(c.UID), Title: c.Spec.Title}
	if c.Spec.Signal != nil {
		rec.Signal = &state.SignalProvenance{Labels: c.Spec.Signal.Labels}
	}
	return rec
}

// rig is the coordination handler over the conversations the existing
// conversation code serves through the transitional bridge — the shape
// cmd/manager composes. The verbs' own (unclassified) results are called, so a
// test reads exactly what the rule returned.
type rig struct {
	*convhandler.Router
	v *Verbs
}

func (r *rig) InvokeMember(ctx context.Context, caller *state.ConversationRecord, agent, task string) (*InvokeResult, error) {
	res, err := r.sync().v.invoke(ctx, contract.InvokeMember{Caller: caller.Name, Agent: agent, Task: task})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (r *rig) CloseCoordinated(ctx context.Context, caller *state.ConversationRecord, target, reason string) error {
	return r.sync().v.closeCoordinated(ctx, caller, target, reason)
}

func (r *rig) Escalate(ctx context.Context, conv *state.ConversationRecord, message string) error {
	return r.sync().v.escalate(ctx, conv, message)
}

func (r *rig) EscalateBudgetExceeded(ctx context.Context, conv *state.ConversationRecord, digest string) error {
	return r.sync().v.escalate(ctx, conv, digest)
}

func (r *rig) ResolveActingCoordinator(ctx context.Context, conv *state.ConversationRecord) (ActingCoordinator, error) {
	return r.sync().v.resolveActing(ctx, conv)
}

func (r *rig) ListOpenRoots(ctx context.Context, caller *state.ConversationRecord) ([]OpenRoot, error) {
	return r.sync().v.openRoots(ctx, caller)
}

func (r *rig) CoordinatorAgents(ctx context.Context, caller *state.ConversationRecord) ([]agentopsv1alpha1.CoordinatorAgentEntry, error) {
	return r.sync().v.coordinatorAgents(ctx, caller)
}

// sync points the handler at whatever the test has since swapped into the
// router — the activity log it records into, the store it reads — so a fixture
// reads the same way it did when the router was the one holding them.
func (r *rig) sync() *rig {
	r.v.Activity = r.Activity
	r.v.Conversations = r.Conversations
	return r
}

func (r *rig) coordinatorChain(ctx context.Context, conv *state.ConversationRecord) (map[string]bool, error) {
	ancestry, err := r.sync().v.ancestry(ctx, conv)
	if err != nil {
		return nil, err
	}
	return domain.CoordinatorChain(ancestry), nil
}

// newRig composes the handler over the router and the bridge that answers the
// conversations contract.
func newRig(router *convhandler.Router) *rig {
	commands := command.NewProcessor(nil)
	bridge := router
	if err := errors.Join(
		command.RegisterWithContext(commands, bridge.CreateMember),
		command.RegisterWithContext(commands, bridge.CloseNamed),
		command.RegisterWithContext(commands, bridge.AppendMemberInput),
	); err != nil {
		panic(err)
	}
	return &rig{Router: router, v: &Verbs{
		Inputs: router.Inputs, Reader: router.Reader, Namespace: router.Namespaces.Control, Conversations: router.Conversations,
		Activity: router.Activity, Commands: commands,
	}}
}

func testBus() command.Transport { return commandbusmemory.Open() }

func coordFixture(t *testing.T, objs ...client.Object) (*rig, client.Client) {
	t.Helper()
	return coordFixtureIntercepting(t, interceptor.Funcs{}, objs...)
}

// coordFixtureIntercepting is coordFixture with the fake client's calls
// routed through funcs — a nil entry falls through to the fake unchanged.
func coordFixtureIntercepting(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) (*rig, client.Client) {
	t.Helper()
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(objs...).
		WithInterceptorFuncs(withAutoUID(funcs)).Build()
	q := &channelshandler.OpQueue{Conversations: newTestStore(c), Runs: newTestRuns(c), Registry: channelshandler.NewRegistry(), Transport: testBus()}
	cmds, queries := peers.Wire(t, peers.Config{
		Reader: c, Client: c, Namespaces: kernel.Namespaces{Control: testNS, Conversations: testNS}, Ops: q,
		Conversations: newTestStore(c), Runs: newTestRuns(c), Blobs: newTestBlobs(c),
	})
	peerSet := convhandler.Peers{Commands: cmds, Queries: queries}
	router := &convhandler.Router{Client: c, Reader: c, Conversations: newTestStore(c), Runs: newTestRuns(c), Blobs: newTestBlobs(c), Inputs: &inputqueue.Queue{Bus: testBus(), Conversations: newTestStore(c)}, Namespaces: kernel.Namespaces{Control: testNS, Conversations: testNS}, Ops: convhandler.NewOutbox(peerSet), Peers: peerSet}
	return newRig(router), c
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

// nsName is a shorthand for the namespaced key every Get in this file needs.
func nsName(name string) types.NamespacedName {
	return types.NamespacedName{Namespace: testNS, Name: name}
}

func nsChannel(name, adapter string) *agentopsv1alpha1.Channel {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = name, testNS
	ch.Spec.Adapter = adapter
	return ch
}

// unreadableConversations is a Conversations store that cannot be listed, as a
// replica's is for the moments after it restarts and before its view is ready.
type unreadableConversations struct {
	state.Collection[state.ConversationRecord]
}

var errNotReady = errors.New("state store not ready")

func (unreadableConversations) List(context.Context, state.Index[state.ConversationRecord], string) ([]state.ConversationRecord, error) {
	return nil, errNotReady
}

// appendInput queues a person's message on the conversation the way the router
// does: a root input, which opens a fresh budget window.
func (r *rig) appendInput(ctx context.Context, conv *state.ConversationRecord, item state.InputItem) error {
	return r.Inputs.Submit(ctx, conv.Name, item.ID, item, func(rec *state.ConversationRecord) {
		if rec.Budget != nil {
			rec.Budget.ResetForInput(time.Now(), rec.CreatedAt)
		}
	})
}

// waitingItems lists the inputs waiting on a conversation's input queue, and
// fails when its record carries one (nothing queues on the record any more).
func waitingItems(t *testing.T, r *rig, name string) []state.InputItem {
	t.Helper()
	if rec := recOf(t, r.Conversations, name); rec.HasLegacyInputs() {
		t.Fatalf("%s: the record must carry no input entry, got %+v", name, rec.LegacyPendingInputs())
	}
	waiting, err := r.Inputs.Waiting(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	items := make([]state.InputItem, 0, len(waiting))
	for i := range waiting {
		items = append(items, waiting[i].Item)
	}
	return items
}

// consumeInputs runs every input waiting on the conversation to the end: claim
// and settle, as a run's report does.
func consumeInputs(t *testing.T, r *rig, name string) {
	t.Helper()
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		claimed, err := r.Inputs.Claim(ctx, name, "test")
		cancel()
		if errors.Is(err, inputqueue.ErrNothing) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Inputs.Settle(t.Context(), claimed.TaskUID, claimed.ClaimToken); err != nil {
			t.Fatal(err)
		}
	}
}
