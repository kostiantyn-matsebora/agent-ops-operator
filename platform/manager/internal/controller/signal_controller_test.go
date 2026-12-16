package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/ingest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signalroute"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state/kube"
)

// queuedInputs reads what the Signal consumer's appendInput submitted onto
// name's own "in.conversation" queue key — the bus, never conv.Spec.Inputs,
// now that signalroute's own append path submits there instead (design
// conversation-inputs-on-convoy-queues).
func queuedInputs(t *testing.T, bus commandbus.Bus, name string) []state.InputItem {
	t.Helper()
	items, err := convinput.Waiting(context.Background(), bus, name)
	if err != nil {
		t.Fatalf("read queue of %s: %v", name, err)
	}
	return items
}

// drainHeadInput claims and settles the oldest queued input of name's own
// "in.conversation" key — what a real claim-and-settle run does — so a
// SECOND input behind it, otherwise blocked (entrylog's own blockedByKey
// rule: an earlier unsettled task of the same key hides every later one from
// Peek), becomes visible.
func drainHeadInput(t *testing.T, bus commandbus.Bus, name string) {
	t.Helper()
	claimer, ok := bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatalf("bus %T has no ClaimKey", bus)
	}
	task, err := claimer.ClaimKey(context.Background(), convinput.Queue, commandbus.Key(name), "test")
	if err != nil {
		t.Fatalf("claim head input of %s: %v", name, err)
	}
	if err := bus.Settle(context.Background(), task.UID, task.Lease.Token); err != nil {
		t.Fatalf("settle head input of %s: %v", name, err)
	}
}

// The Signal consumer and housekeeping (signal-persistence D-3..D-6, D-10,
// D-11, D-13), driven through Reconcile against a fake client — the shape the
// production reconciler sees, minus the work queue (envtest covers that).

const sigNS = "agent-ops"

// sigEnv is one reconciler over a fake cluster, with its activity log, its
// channel-operation queue and a controllable clock.
type sigEnv struct {
	t    *testing.T
	c    client.Client
	r    *SignalReconciler
	acts *activity.Log
	ops  *chat.OpQueue
	bus  commandbus.Bus
	now  time.Time
}

func newSigEnv(t *testing.T, objs ...client.Object) *sigEnv {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := coordinationv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&agentopsv1alpha1.Signal{}, &agentopsv1alpha1.Conversation{}, &agentopsv1alpha1.SignalSource{}).
		WithObjects(objs...).Build()
	acts := activity.New(256)
	backend, err := kube.OpenStores(c, namespace.Namespaces{Control: sigNS, Conversations: sigNS})
	if err != nil {
		t.Fatal(err)
	}
	bus := memory.Open()
	ops := &chat.OpQueue{Conversations: backend.Stores.Conversations, Runs: backend.Stores.Runs, Registry: chat.NewRegistry(), Activity: acts, Bus: bus}
	e := &sigEnv{t: t, c: c, acts: acts, ops: ops, bus: bus, now: time.Now()}
	e.r = &SignalReconciler{
		Client: c, Reader: c, Namespace: sigNS, Activity: acts, Ops: ops, Cooldowns: ingest.NewCooldownBook(),
		Conversations: backend.Stores.Conversations, Runs: backend.Stores.Runs, Blobs: backend.Stores.Blobs,
		Signals: backend.Stores.Signals, CooldownWindows: backend.Stores.Cooldowns, Receipts: backend.Stores.Receipts,
		MaxQueued: 50, Identity: "replica-a", Now: func() time.Time { return e.now }, Bus: bus,
	}
	return e
}

func (e *sigEnv) reconcile(name string) ctrl.Result {
	e.t.Helper()
	res, err := e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: sigNS, Name: name}})
	if err != nil {
		e.t.Fatalf("Reconcile(%s): %v", name, err)
	}
	return res
}

func (e *sigEnv) signal(name string) *agentopsv1alpha1.Signal {
	e.t.Helper()
	var s agentopsv1alpha1.Signal
	if err := e.c.Get(context.Background(), types.NamespacedName{Namespace: sigNS, Name: name}, &s); err != nil {
		e.t.Fatal(err)
	}
	return &s
}

func (e *sigEnv) conversations() []agentopsv1alpha1.Conversation {
	e.t.Helper()
	var l agentopsv1alpha1.ConversationList
	if err := e.c.List(context.Background(), &l, client.InNamespace(sigNS)); err != nil {
		e.t.Fatal(err)
	}
	return l.Items
}

func (e *sigEnv) inputs() []agentopsv1alpha1.ConversationInput {
	e.t.Helper()
	var l agentopsv1alpha1.ConversationInputList
	if err := e.c.List(context.Background(), &l, client.InNamespace(sigNS)); err != nil {
		e.t.Fatal(err)
	}
	return l.Items
}

func (e *sigEnv) source(name string) *agentopsv1alpha1.SignalSource {
	e.t.Helper()
	var s agentopsv1alpha1.SignalSource
	if err := e.c.Get(context.Background(), types.NamespacedName{Namespace: sigNS, Name: name}, &s); err != nil {
		e.t.Fatal(err)
	}
	return &s
}

func (e *sigEnv) events(kind, code string) int {
	evs, _ := e.acts.Since("", 0)
	n := 0
	for _, ev := range evs {
		if ev.Kind == kind && (code == "" || ev.Code == code) {
			n++
		}
	}
	return n
}

func (e *sigEnv) exists(name string) bool {
	err := e.c.Get(context.Background(), types.NamespacedName{Namespace: sigNS, Name: name}, &agentopsv1alpha1.Signal{})
	if err != nil && !apierrors.IsNotFound(err) {
		e.t.Fatal(err)
	}
	return err == nil
}

// record reads a Signal through the store, as the reconciler does: a record
// past its expiry reads as absent although its object still exists until the
// store's sweep deletes it.
func (e *sigEnv) record(name string) (state.SignalRecord, bool) {
	e.t.Helper()
	rec, _, err := e.r.Signals.Get(context.Background(), state.Key(name))
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		e.t.Fatal(err)
	}
	return rec, err == nil
}

func fxSource(name string) *agentopsv1alpha1.SignalSource {
	src := &agentopsv1alpha1.SignalSource{}
	src.Name, src.Namespace = name, sigNS
	src.UID = types.UID("uid-" + name)
	src.Spec.Adapter = "adapter-" + name
	return src
}

func fxPipeline(name string, sources ...string) *agentopsv1alpha1.Pipeline {
	p := &agentopsv1alpha1.Pipeline{}
	p.Name, p.Namespace = name, sigNS
	for _, s := range sources {
		p.Spec.SignalSourceRefs = append(p.Spec.SignalSourceRefs, agentopsv1alpha1.ObjectRef{Name: s})
	}
	p.Spec.AgentCapabilitySpec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "prof-" + name}
	p.Status.Conditions = []metav1.Condition{{
		Type: "Ready", Status: metav1.ConditionTrue, Reason: "Ready", Message: "ready", LastTransitionTime: metav1.Now(),
	}}
	return p
}

func fxChannel(name string) *agentopsv1alpha1.Channel {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = name, sigNS
	ch.Spec.Adapter = "chat-" + name
	return ch
}

// fxSignal builds a Signal owned by source, created at the given time.
func fxSignal(name string, source *agentopsv1alpha1.SignalSource, initiationID string, created time.Time) *agentopsv1alpha1.Signal {
	sig := &agentopsv1alpha1.Signal{}
	sig.Name, sig.Namespace = name, sigNS
	sig.CreationTimestamp = metav1.NewTime(created)
	sig.Spec = agentopsv1alpha1.SignalSpec{
		SourceRef:    agentopsv1alpha1.ObjectRef{Name: source.Name},
		Adapter:      source.Spec.Adapter,
		InitiationID: initiationID,
		Payload:      "payload of " + name,
	}
	scheme := runtime.NewScheme()
	_ = agentopsv1alpha1.AddToScheme(scheme)
	if err := controllerutil.SetControllerReference(source, sig, scheme); err != nil {
		panic(err)
	}
	return sig
}

func chatSignal(name string, source *agentopsv1alpha1.SignalSource, initiationID, channel, payload string, created time.Time) *agentopsv1alpha1.Signal {
	sig := fxSignal(name, source, initiationID, created)
	sig.Spec.Kind = "chat"
	sig.Spec.Payload = payload
	sig.Spec.Labels = map[string]string{
		agentopsv1alpha1.LabelChatChannel: channel,
		agentopsv1alpha1.LabelChatMessage: "msg-" + name,
	}
	sig.Spec.Reader = "reader-key"
	return sig
}

func ref(kind agentopsv1alpha1.ClaimantKind, name string) agentopsv1alpha1.ClaimantRef {
	return agentopsv1alpha1.ClaimantRef{Kind: kind, Name: name}
}

func claimant(name string, state agentopsv1alpha1.ClaimantState) agentopsv1alpha1.SignalClaimant {
	return agentopsv1alpha1.SignalClaimant{Ref: ref(agentopsv1alpha1.ClaimantKindPipeline, name), State: state}
}

func pendingConversation(name string) *agentopsv1alpha1.Conversation {
	c := &agentopsv1alpha1.Conversation{}
	c.Name, c.Namespace = name, sigNS
	c.Status.Phase = agentopsv1alpha1.ConversationPending
	return c
}

// ---- the consumer routes ------------------------------------------------------

func TestConsumerRoutesAndRecordsTheTerminalWrite(t *testing.T) {
	src := fxSource("alerts")
	sig := fxSignal("sig-1", src, "disk-full", time.Now())
	sig.Spec.Severity = agentopsv1alpha1.SeverityWarning
	sig.Spec.Labels = map[string]string{"node": "a"}
	lease := &coordinationv1.Lease{}
	lease.Name, lease.Namespace = LeaderLeaseName, sigNS
	holder := "replica-a_6b1e"
	lease.Spec.HolderIdentity = &holder
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"), sig, lease)

	e.reconcile("sig-1")

	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalRouted || got.Status.Attempts != 1 ||
		got.Status.FirstAttemptAt == nil || got.Status.CompletedAt == nil || got.Status.ConsumedAt == nil {
		t.Fatalf("a terminal Signal must record phase, attempts, firstAttemptAt, completedAt and consumedAt: %+v", got.Status)
	}
	if got.Status.ConsumedBy != holder {
		t.Fatalf("consumedBy = %q, want the leader Lease's holderIdentity %q", got.Status.ConsumedBy, holder)
	}
	if len(got.Status.Claimants) != 1 || got.Status.Claimants[0].State != agentopsv1alpha1.ClaimantRouted ||
		got.Status.Claimants[0].ConversationRef == nil {
		t.Fatalf("claimant not recorded Routed with its conversation: %+v", got.Status.Claimants)
	}
	assertRoutedConversation(t, e, got)
	if s := e.source("alerts"); s.Status.ReceivedTotal != 1 || s.Status.LastReceived == nil {
		t.Fatalf("the source's receipt counters must move once: %+v", s.Status)
	}
	if e.events(activity.KindSignalClaimed, "") != 1 {
		t.Fatal("the claim must be recorded")
	}
}

func assertRoutedConversation(t *testing.T, e *sigEnv, got *agentopsv1alpha1.Signal) {
	t.Helper()
	convs := e.conversations()
	if len(convs) != 1 || convs[0].Name != got.Status.Claimants[0].ConversationRef.Name {
		t.Fatalf("want exactly the recorded conversation, got %d", len(convs))
	}
	conv := convs[0]
	if conv.Spec.CorrelationID != "disk-full" || conv.Spec.PipelineRef == nil || conv.Spec.PipelineRef.Name != "ops" {
		t.Fatalf("conversation must adopt the initiationId and record its claimant: %+v", conv.Spec)
	}
	if conv.Spec.Signal == nil || conv.Spec.Signal.Severity != agentopsv1alpha1.SeverityWarning {
		t.Fatalf("severity must reach the provenance: %+v", conv.Spec.Signal)
	}
	queued := queuedInputs(t, e.bus, conv.Name)
	if len(queued) != 1 || string(queued[0].PayloadRef) != signalroute.InputName("sig-1", state.SignalClaimant{Kind: state.ClaimantKindPipeline, Name: "ops"}) {
		t.Fatalf("the input must be named for the Signal and claimant: %+v", queued)
	}
	ins := e.inputs()
	if len(ins) != 1 || ins[0].Spec.Severity != agentopsv1alpha1.SeverityWarning || ins[0].Spec.Payload != "payload of sig-1" {
		t.Fatalf("input not carrying the message: %+v", ins)
	}
}

func TestConsumerFallsBackToItsOwnIdentityWithoutALease(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"), fxSignal("sig-1", src, "x", time.Now()))
	e.reconcile("sig-1")
	if got := e.signal("sig-1").Status.ConsumedBy; got != "replica-a" {
		t.Fatalf("consumedBy = %q, want the replica identity", got)
	}
}

func TestConsumerFansOutToEveryReadyClaimantOnce(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t, src, fxPipeline("one", "alerts"), fxPipeline("two", "alerts"), fxSignal("sig-1", src, "x", time.Now()))
	e.reconcile("sig-1")
	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalRouted || len(got.Status.Claimants) != 2 || len(e.conversations()) != 2 {
		t.Fatalf("both claimants must be routed to their own conversation: %+v / %d", got.Status, len(e.conversations()))
	}
	if e.source("alerts").Status.ReceivedTotal != 1 {
		t.Fatal("receivedTotal moves once per signal, not once per claimant")
	}
}

func TestConsumerOneClaimantsConversationNeverAnswersForAnother(t *testing.T) {
	src := fxSource("alerts")
	// "one" already has an open conversation with the id; "two" does not.
	existing := &agentopsv1alpha1.Conversation{}
	existing.Name, existing.Namespace = "existing", sigNS
	existing.Spec.CorrelationID = "x"
	existing.Spec.PipelineRef = &agentopsv1alpha1.ObjectRef{Name: "one"}
	e := newSigEnv(t, src, fxPipeline("one", "alerts"), fxPipeline("two", "alerts"), existing, fxSignal("sig-1", src, "x", time.Now()))
	e.reconcile("sig-1")

	convs := e.conversations()
	if len(convs) != 2 {
		t.Fatalf("two's attempt must create its own conversation; got %d", len(convs))
	}
	for _, c := range convs {
		if c.Name == "existing" {
			if n := len(queuedInputs(t, e.bus, c.Name)); n != 1 {
				t.Fatalf("one's conversation takes exactly one's append: %d", n)
			}
			continue
		}
		if c.Spec.PipelineRef == nil || c.Spec.PipelineRef.Name != "two" {
			t.Fatalf("the new conversation belongs to the second claimant: %+v", c.Spec)
		}
	}
}

// ---- drops --------------------------------------------------------------------

func TestConsumerDropsUnclaimedLoudly(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t, src, fxSignal("sig-1", src, "x", time.Now()))
	e.reconcile("sig-1")
	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalDropped || got.Status.Reason != agentopsv1alpha1.SignalDropUnclaimed ||
		got.Status.CompletedAt == nil || len(got.Status.Claimants) != 0 {
		t.Fatalf("want Dropped/unclaimed before any snapshot: %+v", got.Status)
	}
	if len(e.conversations()) != 0 {
		t.Fatal("an unclaimed signal creates no conversation")
	}
	if e.events(activity.KindSignalDropped, activity.CodeUnclaimed) != 1 {
		t.Fatal("an unclaimed drop is as loud as the unwired drop always was")
	}
}

type chatDropCase struct {
	name    string
	objs    func(src *agentopsv1alpha1.SignalSource) []client.Object
	backlog int
	payload string
	reason  agentopsv1alpha1.SignalDropReason
	code    string
	notice  string
}

func runChatDropCase(t *testing.T, tc chatDropCase) {
	src := fxSource("chat")
	ch := fxChannel("surface")
	objs := []client.Object{src, ch, chatSignal("sig-1", src, "c-1", "surface", tc.payload, time.Now())}
	objs = append(objs, tc.objs(src)...)
	for i := 0; i < tc.backlog; i++ {
		objs = append(objs, pendingConversation(fmt.Sprintf("pending-%d", i)))
	}
	e := newSigEnv(t, objs...)
	e.reconcile("sig-1")

	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalDropped || got.Status.Reason != tc.reason {
		t.Fatalf("want Dropped/%s, got %+v", tc.reason, got.Status)
	}
	if e.events(activity.KindSignalDropped, tc.code) != 1 {
		t.Fatalf("want one %s drop event", tc.code)
	}
	op := claimOp(e.ops, ch.Spec.Adapter)
	if op == nil || op.Message == nil || !strings.Contains(op.Message.Body, tc.notice) {
		t.Fatalf("the surface must be told %q, got %+v", tc.notice, op)
	}
	if op.Message.InReplyTo != "msg-sig-1" {
		t.Fatalf("the notice must answer the message that provoked it, got %q", op.Message.InReplyTo)
	}
	if tc.name == "ambiguous" && len(op.Message.Choices) != 2 {
		t.Fatalf("the ambiguous notice offers each claimant as a choice: %+v", op.Message.Choices)
	}
}

func TestConsumerChatDropsTellTheSurface(t *testing.T) {
	cases := []chatDropCase{
		{"unclaimed", func(*agentopsv1alpha1.SignalSource) []client.Object { return nil }, 0, "hello",
			agentopsv1alpha1.SignalDropUnclaimed, activity.CodeUnclaimed, "Nothing here is wired"},
		{"ambiguous", func(*agentopsv1alpha1.SignalSource) []client.Object {
			return []client.Object{fxPipeline("one", "chat"), fxPipeline("two", "chat")}
		}, 0, "hello", agentopsv1alpha1.SignalDropAmbiguous, activity.CodeAmbiguous, "don't know who you meant"},
		{"capacity", func(*agentopsv1alpha1.SignalSource) []client.Object {
			return []client.Object{fxPipeline("one", "chat")}
		}, 50, "hello", agentopsv1alpha1.SignalDropCapacity, activity.CodeAtCapacity, "At capacity"},
		{"capacity-addressed", func(*agentopsv1alpha1.SignalSource) []client.Object {
			return []client.Object{fxPipeline("one", "chat")}
		}, 50, "/one do it", agentopsv1alpha1.SignalDropCapacity, activity.CodeAtCapacity, "At capacity"},
		{"unknown-target", func(*agentopsv1alpha1.SignalSource) []client.Object {
			return []client.Object{fxPipeline("one", "chat")}
		}, 0, "/nope do it", agentopsv1alpha1.SignalDropUnclaimed, activity.CodeUnclaimed, "Unknown pipeline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runChatDropCase(t, tc) })
	}
}

func TestConsumerChatWithoutAChannelIsUnaddressable(t *testing.T) {
	src := fxSource("chat")
	e := newSigEnv(t, src, fxPipeline("one", "chat"), chatSignal("sig-1", src, "c-1", "ghost", "hello", time.Now()))
	e.reconcile("sig-1")
	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalDropped || got.Status.Reason != agentopsv1alpha1.SignalDropUnaddressable {
		t.Fatalf("want Dropped/unaddressable, got %+v", got.Status)
	}
	if e.events(activity.KindSignalDropped, activity.CodeUnaddressable) != 1 {
		t.Fatal("an unaddressable drop is loud")
	}
}

func TestConsumerCooldownSuppressesARepeatAndIsNotLoud(t *testing.T) {
	src := fxSource("alerts")
	base := time.Now()
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"),
		fxSignal("sig-1", src, "flap", base), fxSignal("sig-2", src, "flap", base.Add(time.Second)))
	e.reconcile("sig-1")
	e.reconcile("sig-2")

	if got := e.signal("sig-1").Status.Phase; got != agentopsv1alpha1.SignalRouted {
		t.Fatalf("the first is routed, got %s", got)
	}
	second := e.signal("sig-2")
	if second.Status.Phase != agentopsv1alpha1.SignalDropped || second.Status.Reason != agentopsv1alpha1.SignalDropCooldown {
		t.Fatalf("the repeat inside the window is Dropped/cooldown, got %+v", second.Status)
	}
	if len(e.conversations()) != 1 {
		t.Fatal("a suppressed repeat opens nothing")
	}
	if e.events(activity.KindSignalDropped, "") != 0 {
		t.Fatal("cooldown is the one drop that is not surfaced as an event")
	}
	if cd := e.source("alerts").Status.Cooldown; len(cd) != 1 || cd[0].InitiationID != "flap" {
		t.Fatalf("the window must be recorded on the source: %+v", cd)
	}
}

func TestConsumerChatIsNotSubjectToCooldown(t *testing.T) {
	src := fxSource("chat")
	base := time.Now()
	e := newSigEnv(t, src, fxChannel("surface"), fxPipeline("one", "chat"),
		chatSignal("sig-1", src, "same", "surface", "hi", base), chatSignal("sig-2", src, "same", "surface", "hi again", base.Add(time.Second)))
	e.reconcile("sig-1")
	e.reconcile("sig-2")
	if got := e.signal("sig-2").Status.Phase; got != agentopsv1alpha1.SignalRouted {
		t.Fatalf("a person asking twice means it twice, got %s", got)
	}
	convs := e.conversations()
	if len(convs) != 1 {
		t.Fatalf("the repeat is appended to the open conversation: %d convs", len(convs))
	}
	drainHeadInput(t, e.bus, convs[0].Name)
	if n := len(queuedInputs(t, e.bus, convs[0].Name)); n != 1 {
		t.Fatalf("the repeat is appended to the open conversation, found %d behind the first", n)
	}
}

// ---- addressed chat -----------------------------------------------------------

func TestConsumerAddressedChatTakesTheNamedTargetAsItsOneClaimant(t *testing.T) {
	src := fxSource("chat")
	ch := fxChannel("surface")
	// two Pipelines serve the source; the message names a third that does not.
	e := newSigEnv(t, src, ch, fxPipeline("one", "chat"), fxPipeline("two", "chat"), fxPipeline("k8s-ops"),
		chatSignal("sig-1", src, "c-1", "surface", "/k8s-ops check nodes", time.Now()))
	e.reconcile("sig-1")

	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalRouted || len(got.Status.Claimants) != 1 || got.Status.Claimants[0].Ref.Name != "k8s-ops" {
		t.Fatalf("the named target is the one claimant: %+v", got.Status)
	}
	convs := e.conversations()
	if len(convs) != 1 || convs[0].Spec.CorrelationID != "c-1" {
		t.Fatalf("an addressed conversation adopts the initiationId: %+v", convs)
	}
	if ins := e.inputs(); len(ins) != 1 || ins[0].Spec.Payload != "check nodes" {
		t.Fatalf("the task, not the address, is what the agent receives: %+v", ins)
	}
	bound := false
	for _, r := range convs[0].Spec.ChannelRefs {
		bound = bound || r.Name == "surface"
	}
	if !bound {
		t.Fatalf("an addressed conversation binds the addressing channel: %+v", convs[0].Spec.ChannelRefs)
	}
	if convs[0].Spec.OriginReader == nil || convs[0].Spec.OriginReader.Channel != "surface" {
		t.Fatalf("the person who typed it is owed the read mark: %+v", convs[0].Spec.OriginReader)
	}
	if op := claimOp(e.ops, ch.Spec.Adapter); op != nil {
		t.Fatalf("a routed message tells the surface nothing: %+v", op)
	}
}

// ---- idempotency --------------------------------------------------------------

func TestConsumerRedoAfterALostStatusWriteCreatesNothingTwice(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"), fxSignal("sig-1", src, "x", time.Now()))
	e.reconcile("sig-1")
	convs, ins := len(e.conversations()), len(e.inputs())

	// The leader died after creating the conversation and the input but before
	// the status write landed: the Signal reads as never processed, while the
	// snapshot-then-route ordering means a real crash leaves the snapshot. Wipe
	// to the snapshot to model that, then to nothing for the harsher case.
	for _, keepSnapshot := range []bool{true, false} {
		redoAfterLostStatus(t, e, src, keepSnapshot, convs, ins)
	}
}

func redoAfterLostStatus(t *testing.T, e *sigEnv, src *agentopsv1alpha1.SignalSource, keepSnapshot bool, convs, ins int) {
	t.Helper()
	sig := e.signal("sig-1")
	sig.Status = agentopsv1alpha1.SignalStatus{}
	if keepSnapshot {
		sig.Status.Claimants = []agentopsv1alpha1.SignalClaimant{claimant("ops", agentopsv1alpha1.ClaimantRouting)}
	}
	if err := e.c.Status().Update(context.Background(), sig); err != nil {
		t.Fatal(err)
	}
	if !keepSnapshot {
		// a new leader has no memory of the old one's cooldown spend
		e.r.Cooldowns = ingest.NewCooldownBook()
		if err := e.c.Get(context.Background(), types.NamespacedName{Namespace: sigNS, Name: "alerts"}, src); err != nil {
			t.Fatal(err)
		}
		src.Status.Cooldown = nil
		if err := e.c.Status().Update(context.Background(), src); err != nil {
			t.Fatal(err)
		}
	}
	e.reconcile("sig-1")
	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalRouted {
		t.Fatalf("keepSnapshot=%v: the repeated pass records Routed, got %+v", keepSnapshot, got.Status)
	}
	if len(e.conversations()) != convs || len(e.inputs()) != ins {
		t.Fatalf("keepSnapshot=%v: a repeated pass must create nothing twice (convs %d->%d, inputs %d->%d)",
			keepSnapshot, convs, len(e.conversations()), ins, len(e.inputs()))
	}
	if conv := e.conversations()[0]; len(queuedInputs(t, e.bus, conv.Name)) != 1 {
		t.Fatalf("keepSnapshot=%v: the input is queued once, got %d", keepSnapshot, len(queuedInputs(t, e.bus, conv.Name)))
	}
}

func TestConsumerRedoDoesNotAppendAnInputAlreadyConsumed(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"), fxSignal("sig-1", src, "x", time.Now()))
	e.reconcile("sig-1")

	// dispatch consumed the input: claimed and settled off the bus (the way
	// /work and /work/done do it for real), run history cites the payload
	// ref, and the ConversationInput blob object went with it.
	conv := e.conversations()[0]
	queued := queuedInputs(t, e.bus, conv.Name)
	if len(queued) != 1 {
		t.Fatalf("want exactly one queued input before the redo, got %d", len(queued))
	}
	inputID, name := queued[0].ID, string(queued[0].PayloadRef)
	claimer, ok := e.bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatalf("bus %T has no ClaimKey", e.bus)
	}
	task, err := claimer.ClaimKey(context.Background(), convinput.Queue, commandbus.Key(conv.Name), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.bus.Settle(context.Background(), task.UID, task.Lease.Token); err != nil {
		t.Fatal(err)
	}
	conv.Status.Runs = []agentopsv1alpha1.RunStatus{{
		RunID:  "run-1",
		Inputs: []agentopsv1alpha1.RecordedInput{{ID: inputID, PayloadRef: &agentopsv1alpha1.ObjectRef{Name: name}}},
	}}
	if err := e.c.Status().Update(context.Background(), &conv); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Delete(context.Background(), &agentopsv1alpha1.ConversationInput{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: sigNS}}); err != nil {
		t.Fatal(err)
	}

	sig := e.signal("sig-1")
	sig.Status = agentopsv1alpha1.SignalStatus{Claimants: []agentopsv1alpha1.SignalClaimant{claimant("ops", agentopsv1alpha1.ClaimantRouting)}}
	if err := e.c.Status().Update(context.Background(), sig); err != nil {
		t.Fatal(err)
	}
	e.reconcile("sig-1")

	if conv := e.conversations()[0]; len(queuedInputs(t, e.bus, conv.Name)) != 0 {
		t.Fatal("an input the run history already cites is delivered")
	}
	if len(e.inputs()) != 0 {
		t.Fatal("no ConversationInput is recreated for a delivered message")
	}
	if e.signal("sig-1").Status.Phase != agentopsv1alpha1.SignalRouted {
		t.Fatal("the repeated pass still records Routed")
	}
}

func TestConsumerRepeatOfAnOpenConversationIsAppendedAsARecurrence(t *testing.T) {
	src := fxSource("alerts")
	base := time.Now()
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"),
		fxSignal("sig-1", src, "x", base), fxSignal("sig-2", src, "x", base.Add(time.Second)))
	e.r.Cooldowns = nil // no cooldown book: "outside the window"
	e.reconcile("sig-1")

	conv := e.conversations()[0]
	conv.Status.SessionID = "sess-1"
	if err := e.c.Status().Update(context.Background(), &conv); err != nil {
		t.Fatal(err)
	}
	e.reconcile("sig-2")

	convs := e.conversations()
	if len(convs) != 1 {
		t.Fatalf("one conversation, two inputs: %d", len(convs))
	}
	drainHeadInput(t, e.bus, convs[0].Name)
	second := queuedInputs(t, e.bus, convs[0].Name)
	if len(second) != 1 {
		t.Fatalf("one conversation, two inputs, found %d behind the first", len(second))
	}
	if second[0].Type != string(agentopsv1alpha1.InputRecurrence) {
		t.Fatalf("the repeat resumes with context: %+v", second[0])
	}
	if got := e.signal("sig-2").Status.Claimants[0].ConversationRef.Name; got != convs[0].Name {
		t.Fatalf("the second Signal records the same conversation, got %q", got)
	}
}

func TestConsumerSnapshotIsNeverRewired(t *testing.T) {
	src := fxSource("alerts")
	sig := fxSignal("sig-1", src, "x", time.Now())
	sig.Status.Claimants = []agentopsv1alpha1.SignalClaimant{claimant("old", agentopsv1alpha1.ClaimantRouting)}
	// "new" now claims the source; "old" still exists but no longer does.
	e := newSigEnv(t, src, fxPipeline("old"), fxPipeline("new", "alerts"), sig)
	e.reconcile("sig-1")
	got := e.signal("sig-1")
	if len(got.Status.Claimants) != 1 || got.Status.Claimants[0].Ref.Name != "old" ||
		got.Status.Claimants[0].State != agentopsv1alpha1.ClaimantRouted {
		t.Fatalf("a re-wire must not reach an in-flight signal: %+v", got.Status.Claimants)
	}
	for _, c := range e.conversations() {
		if c.Spec.PipelineRef.Name == "new" {
			t.Fatal("the new claimant must not receive the in-flight signal")
		}
	}
}

func TestConsumerRoutesOnlyNonTerminalClaimants(t *testing.T) {
	src := fxSource("alerts")
	sig := fxSignal("sig-1", src, "x", time.Now())
	done := claimant("done", agentopsv1alpha1.ClaimantRouted)
	done.ConversationRef = &agentopsv1alpha1.ObjectRef{Name: "conv-done"}
	sig.Status.Phase = agentopsv1alpha1.SignalPartiallyRouted
	sig.Status.Claimants = []agentopsv1alpha1.SignalClaimant{done, claimant("todo", agentopsv1alpha1.ClaimantRouting)}
	e := newSigEnv(t, src, fxPipeline("done", "alerts"), fxPipeline("todo", "alerts"), sig)
	e.reconcile("sig-1")

	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalRouted || got.Status.Claimants[0].ConversationRef.Name != "conv-done" {
		t.Fatalf("the Routed entry is untouched and the phase rolls up: %+v", got.Status)
	}
	convs := e.conversations()
	if len(convs) != 1 || convs[0].Spec.PipelineRef.Name != "todo" {
		t.Fatalf("only the non-terminal claimant is attempted: %+v", convs)
	}
}

func TestConsumerDeletedClaimantIsSkippedNeverFailed(t *testing.T) {
	src := fxSource("alerts")
	sig := fxSignal("sig-1", src, "x", time.Now())
	sig.Status.Claimants = []agentopsv1alpha1.SignalClaimant{claimant("gone", agentopsv1alpha1.ClaimantRouting)}
	e := newSigEnv(t, src, sig)
	e.reconcile("sig-1")
	got := e.signal("sig-1")
	if got.Status.Claimants[0].State != agentopsv1alpha1.ClaimantSkipped || got.Status.Claimants[0].Reason == "" {
		t.Fatalf("a deleted claimant is Skipped with a reason: %+v", got.Status.Claimants[0])
	}
	if got.Status.Phase != agentopsv1alpha1.SignalFailed {
		t.Fatalf("every claimant terminal and none Routed rolls up to Failed, got %s", got.Status.Phase)
	}
	if e.events(activity.KindSignalFailed, "") != 1 {
		t.Fatal("Failed is surfaced as loudly as the unwired drop")
	}
}

// ---- backlog full -------------------------------------------------------------

func TestConsumerMachineSignalWaitsForABacklogThatDrains(t *testing.T) {
	src := fxSource("alerts")
	objs := []client.Object{src, fxPipeline("ops", "alerts"), fxSignal("sig-1", src, "x", time.Now())}
	for i := 0; i < 50; i++ {
		objs = append(objs, pendingConversation(fmt.Sprintf("pending-%d", i)))
	}
	e := newSigEnv(t, objs...)

	res := e.reconcile("sig-1")
	got := e.signal("sig-1")
	if got.Status.Phase == agentopsv1alpha1.SignalDropped || state.TerminalSignalPhase(string(got.Status.Phase)) {
		t.Fatalf("a machine signal at a full backlog must not end, got %s", got.Status.Phase)
	}
	if len(got.Status.Claimants) != 1 || got.Status.Claimants[0].State != agentopsv1alpha1.ClaimantRouting {
		t.Fatalf("its claimant stays Routing: %+v", got.Status.Claimants)
	}
	if res.RequeueAfter != DefaultSignalRetryInterval {
		t.Fatalf("it is requeued with a delay, got %+v", res)
	}
	if got.Status.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", got.Status.Attempts)
	}
	first := got.Status.FirstAttemptAt.Time

	// the backlog drains
	for i := 0; i < 50; i++ {
		if err := e.c.Delete(context.Background(), pendingConversation(fmt.Sprintf("pending-%d", i))); err != nil {
			t.Fatal(err)
		}
	}
	e.now = e.now.Add(time.Minute)
	e.reconcile("sig-1")
	got = e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalRouted || got.Status.Attempts != 2 {
		t.Fatalf("a later pass routes it as attempt 2, got %+v", got.Status)
	}
	if !got.Status.FirstAttemptAt.Time.Equal(first) {
		t.Fatal("firstAttemptAt keeps the first pass's time")
	}
}

// ---- ordering and exclusion ---------------------------------------------------

func TestConsumerMessagesOfOneConversationGoInArrivalOrder(t *testing.T) {
	src := fxSource("chat")
	base := time.Now()
	e := newSigEnv(t, src, fxChannel("surface"), fxPipeline("one", "chat"),
		chatSignal("sig-b", src, "conv", "surface", "second", base.Add(2*time.Second)),
		chatSignal("sig-a", src, "conv", "surface", "first", base))
	e.r.OrderRetry = time.Millisecond

	// the later message is reconciled first: it must wait its turn
	res := e.reconcile("sig-b")
	if res.RequeueAfter == 0 || len(e.conversations()) != 0 {
		t.Fatalf("an earlier in-flight message goes first: %+v, %d conversations", res, len(e.conversations()))
	}
	if e.signal("sig-b").Status.Attempts != 0 {
		t.Fatal("a message waiting its turn has not started an attempt")
	}
	e.reconcile("sig-a")
	e.reconcile("sig-b")

	convs := e.conversations()
	if len(convs) != 1 {
		t.Fatalf("exactly one conversation with both messages: %d", len(convs))
	}
	head := queuedInputs(t, e.bus, convs[0].Name)
	if len(head) != 1 {
		t.Fatalf("want the head queued, got %d", len(head))
	}
	firstRef := string(head[0].PayloadRef)
	drainHeadInput(t, e.bus, convs[0].Name)
	tail := queuedInputs(t, e.bus, convs[0].Name)
	if len(tail) != 1 {
		t.Fatalf("want one more behind the first, got %d", len(tail))
	}
	secondRef := string(tail[0].PayloadRef)
	ins := map[string]string{}
	for _, in := range e.inputs() {
		ins[in.Name] = in.Spec.Payload
	}
	first, second := ins[firstRef], ins[secondRef]
	if first != "first" || second != "second" {
		t.Fatalf("appended out of order: %q then %q", first, second)
	}
}

func TestConsumerOrderTiesBreakByName(t *testing.T) {
	src := fxSource("alerts")
	same := time.Now().Truncate(time.Second)
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"),
		fxSignal("sig-b", src, "k", same), fxSignal("sig-a", src, "k", same))
	if res := e.reconcile("sig-b"); res.RequeueAfter == 0 {
		t.Fatal("same second: the lower name goes first")
	}
	e.reconcile("sig-a")
	if e.signal("sig-a").Status.Attempts != 1 {
		t.Fatal("sig-a is the head")
	}
}

func TestConsumerTerminalPredecessorDoesNotBlock(t *testing.T) {
	src := fxSource("alerts")
	base := time.Now()
	first := fxSignal("sig-a", src, "k", base)
	first.Status.Phase = agentopsv1alpha1.SignalDropped
	first.Status.Reason = agentopsv1alpha1.SignalDropCooldown
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"), first, fxSignal("sig-b", src, "k", base.Add(time.Second)))
	e.reconcile("sig-b")
	if e.signal("sig-b").Status.Attempts != 1 {
		t.Fatal("a finished predecessor is no reason to wait")
	}
}

func TestConsumerDifferentConversationsDoNotBlockEachOther(t *testing.T) {
	src := fxSource("alerts")
	base := time.Now()
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"),
		fxSignal("sig-a", src, "k1", base), fxSignal("sig-b", src, "k2", base.Add(time.Second)))
	// sig-a's key is held by a consumer mid-pass; sig-b proceeds.
	if !e.r.acquire("alerts\x00k1") {
		t.Fatal("acquire")
	}
	e.reconcile("sig-b")
	if e.signal("sig-b").Status.Phase != agentopsv1alpha1.SignalRouted {
		t.Fatal("another conversation runs in parallel")
	}
	if res := e.reconcile("sig-a"); res.RequeueAfter == 0 || e.signal("sig-a").Status.Attempts != 0 {
		t.Fatal("a held key is not entered twice")
	}
	e.r.release("alerts\x00k1")
	e.reconcile("sig-a")
	if e.signal("sig-a").Status.Phase != agentopsv1alpha1.SignalRouted {
		t.Fatal("released: processed")
	}
}

func TestConsumerCooldownIsConsistentUnderConcurrentConsumers(t *testing.T) {
	src := fxSource("alerts")
	base := time.Now()
	objs := []client.Object{src, fxPipeline("ops", "alerts")}
	for i := 0; i < 8; i++ {
		objs = append(objs, fxSignal(fmt.Sprintf("sig-%d", i), src, fmt.Sprintf("k%d", i), base.Add(time.Duration(i)*time.Second)))
	}
	objs = append(objs, fxSignal("sig-dup", src, "k0", base.Add(time.Hour)))
	e := newSigEnv(t, objs...)

	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func(i int) {
			defer func() { done <- struct{}{} }()
			_, _ = e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: sigNS, Name: fmt.Sprintf("sig-%d", i)}})
		}(i)
	}
	for i := 0; i < 8; i++ {
		<-done
	}
	e.reconcile("sig-dup")
	if got := e.signal("sig-dup"); got.Status.Reason != agentopsv1alpha1.SignalDropCooldown {
		t.Fatalf("a repeated initiationId is suppressed exactly once, got %+v", got.Status)
	}
	if n := len(e.source("alerts").Status.Cooldown); n != 8 {
		t.Fatalf("every concurrent admission is recorded, neither overwriting the other: %d of 8", n)
	}
}

// ---- housekeeping -------------------------------------------------------------

func TestHousekeepingRetryDeadlineFailsAnExhaustedClaimantAndRollsUpRouted(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t)
	past := metav1.NewTime(e.now.Add(-2 * time.Hour))
	sig := fxSignal("sig-1", src, "x", past.Time)
	sig.Status.Phase = agentopsv1alpha1.SignalPartiallyRouted
	sig.Status.FirstAttemptAt = &past
	sig.Status.Claimants = []agentopsv1alpha1.SignalClaimant{
		claimant("routed", agentopsv1alpha1.ClaimantRouted), claimant("stuck", agentopsv1alpha1.ClaimantRouting)}
	if err := e.c.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Create(context.Background(), sig); err != nil {
		t.Fatal(err)
	}
	e.reconcile("sig-1")

	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalRouted || got.Status.CompletedAt == nil || got.Status.ConsumedBy == "" {
		t.Fatalf("the exhausted claimant rolls up to Routed and the write records the leader: %+v", got.Status)
	}
	if c := got.Status.Claimants[1]; c.State != agentopsv1alpha1.ClaimantFailed || !strings.Contains(c.Reason, "retry deadline") {
		t.Fatalf("exhausted claimant must be Failed with the exhaustion recorded: %+v", c)
	}
	if got.Status.Claimants[0].State != agentopsv1alpha1.ClaimantRouted {
		t.Fatal("the routed claimant is untouched")
	}
	if e.events(activity.KindSignalFailed, "") != 0 {
		t.Fatal("a Signal that rolled up to Routed is not a Failed one")
	}
}

func TestHousekeepingPoisonSignalEndsFailedLoudly(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t)
	past := metav1.NewTime(e.now.Add(-2 * time.Hour))
	sig := fxSignal("sig-1", src, "x", past.Time)
	sig.Status.FirstAttemptAt = &past
	sig.Status.Claimants = []agentopsv1alpha1.SignalClaimant{claimant("stuck", agentopsv1alpha1.ClaimantRouting)}
	if err := e.c.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Create(context.Background(), sig); err != nil {
		t.Fatal(err)
	}
	e.reconcile("sig-1")
	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalFailed {
		t.Fatalf("phase = %s, want Failed", got.Status.Phase)
	}
	if e.events(activity.KindSignalFailed, activity.CodeRetryExhausted) != 1 {
		t.Fatal("Failed is surfaced as loudly as the unwired drop")
	}
}

func TestHousekeepingPreFanOutDeadlineDropsExhausted(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t)
	past := metav1.NewTime(e.now.Add(-2 * time.Hour))
	sig := fxSignal("sig-1", src, "x", past.Time)
	sig.Status.FirstAttemptAt = &past
	if err := e.c.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Create(context.Background(), sig); err != nil {
		t.Fatal(err)
	}
	e.reconcile("sig-1")
	got := e.signal("sig-1")
	if got.Status.Phase != agentopsv1alpha1.SignalDropped || got.Status.Reason != agentopsv1alpha1.SignalDropExhausted {
		t.Fatalf("want Dropped/exhausted, got %+v", got.Status)
	}
}

func TestHousekeepingASignalNeverPassedIsNotExpiredByItsAge(t *testing.T) {
	src := fxSource("alerts")
	old := time.Now().Add(-48 * time.Hour)
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"), fxSignal("sig-1", src, "x", old))
	e.reconcile("sig-1")
	if got := e.signal("sig-1").Status.Phase; got != agentopsv1alpha1.SignalRouted {
		t.Fatalf("the deadline runs from the first attempt, not the object's age: %s", got)
	}
}

func TestHousekeepingPerSourceCapEvictsTheOldestFirst(t *testing.T) {
	src := fxSource("alerts")
	base := time.Now().Add(-time.Hour)
	objs := []client.Object{src}
	for i := 0; i < 4; i++ {
		objs = append(objs, fxSignal(fmt.Sprintf("sig-%d", i), src, fmt.Sprintf("k%d", i), base.Add(time.Duration(i)*time.Minute)))
	}
	// after fan-out, to prove Dropped stays pre-fan-out
	fanned := fxSignal("sig-fan", src, "kf", base.Add(-time.Minute))
	fanned.Status.Phase = agentopsv1alpha1.SignalPartiallyRouted
	fanned.Status.Claimants = []agentopsv1alpha1.SignalClaimant{
		claimant("routed", agentopsv1alpha1.ClaimantRouted), claimant("stuck", agentopsv1alpha1.ClaimantRouting)}
	objs = append(objs, fanned)
	e := newSigEnv(t, objs...)
	e.r.MaxPerSource = 4 // 5 live: one over

	e.reconcile("sig-fan")
	got := e.signal("sig-fan")
	if got.Status.Phase != agentopsv1alpha1.SignalRouted || got.Status.Claimants[1].State != agentopsv1alpha1.ClaimantFailed ||
		!strings.Contains(got.Status.Claimants[1].Reason, "overflow") {
		t.Fatalf("overflow after fan-out fails the routing claimant, never re-drops: %+v", got.Status)
	}
	if got.Status.Reason != "" || got.Status.CompletedAt == nil {
		t.Fatalf("no drop reason after fan-out, completedAt set: %+v", got.Status)
	}
	// a newer signal's pass leaves the (now terminal) oldest alone and evicts nobody else
	e.reconcile("sig-3")
	if got := e.signal("sig-3").Status.Phase; got != agentopsv1alpha1.SignalDropped && got != "" && got != agentopsv1alpha1.SignalRouted {
		t.Fatalf("unexpected phase %s", got)
	}
}

func TestHousekeepingOverflowDropsAPreFanOutSignal(t *testing.T) {
	src := fxSource("alerts")
	base := time.Now().Add(-time.Hour)
	objs := []client.Object{src}
	for i := 0; i < 3; i++ {
		objs = append(objs, fxSignal(fmt.Sprintf("sig-%d", i), src, fmt.Sprintf("k%d", i), base.Add(time.Duration(i)*time.Minute)))
	}
	e := newSigEnv(t, objs...)
	e.r.MaxPerSource = 2

	e.reconcile("sig-0") // the oldest, in its own pass
	got := e.signal("sig-0")
	if got.Status.Phase != agentopsv1alpha1.SignalDropped || got.Status.Reason != agentopsv1alpha1.SignalDropOverflow {
		t.Fatalf("want Dropped/overflow, got %+v", got.Status)
	}
	if e.events(activity.KindSignalDropped, activity.CodeOverflow) != 1 {
		t.Fatal("an eviction is counted and logged")
	}
	if len(e.conversations()) != 0 {
		t.Fatal("an evicted signal routes nothing")
	}
	// the survivors are within the cap and are not evicted
	for _, n := range []string{"sig-1", "sig-2"} {
		if got := e.signal(n); got.Status.Reason == agentopsv1alpha1.SignalDropOverflow {
			t.Fatalf("%s must survive", n)
		}
	}
}

func TestHousekeepingCapIgnoresOtherSourcesAndTerminalSignals(t *testing.T) {
	a, b := fxSource("a"), fxSource("b")
	base := time.Now().Add(-time.Hour)
	done := fxSignal("done", a, "d", base)
	done.Status.Phase = agentopsv1alpha1.SignalRouted
	e := newSigEnv(t, a, b, fxPipeline("ops", "a", "b"), done,
		fxSignal("a1", a, "k1", base.Add(time.Minute)), fxSignal("b1", b, "k2", base.Add(time.Minute)),
		fxSignal("b2", b, "k3", base.Add(2*time.Minute)))
	e.r.MaxPerSource = 1
	e.reconcile("a1")
	if got := e.signal("a1").Status; got.Reason == agentopsv1alpha1.SignalDropOverflow {
		t.Fatalf("one live signal on source a is within the cap of 1: %+v", got)
	}
}

// A terminal Signal removes itself: the consumer writes the instant it expires,
// completedAt plus its phase's TTL, and the store's sweep deletes it then. Here
// the three phases are found terminal with no expiry (written by an earlier
// build) and each is stamped from its own completion and its own TTL.
func TestHousekeepingTTLsAreMeasuredFromCompletionPerPhase(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t)
	created := e.now.Add(-50 * time.Minute)
	done := e.now.Add(-time.Hour).UTC().Truncate(time.Second)
	mk := func(name string, phase agentopsv1alpha1.SignalPhase) {
		sig := fxSignal(name, src, name, created)
		sig.Status.Phase = phase
		at := metav1.NewTime(done)
		sig.Status.CompletedAt = &at
		if err := e.c.Create(context.Background(), sig); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.c.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	mk("dropped", agentopsv1alpha1.SignalDropped)
	mk("routed", agentopsv1alpha1.SignalRouted)
	mk("failed", agentopsv1alpha1.SignalFailed)

	for name, ttl := range map[string]time.Duration{"dropped": 4 * time.Hour, "routed": 8 * time.Hour, "failed": 72 * time.Hour} {
		res := e.reconcile(name)
		if res.RequeueAfter != 0 {
			t.Errorf("%s: nothing waits on the TTL any more, got %+v", name, res)
		}
		rec, ok := e.record(name)
		if !ok {
			t.Fatalf("%s: one hour past completion is inside every TTL", name)
		}
		if rec.ExpiresAt == nil || !rec.ExpiresAt.Equal(done.Add(ttl)) {
			t.Errorf("%s: expires %v, want completedAt+%s = %v", name, rec.ExpiresAt, ttl, done.Add(ttl))
		}
	}
}

func TestHousekeepingTTLRunsFromCompletionNotCreation(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t)
	// created 9h ago (past the 8h TTL), completed only now
	sig := fxSignal("late", src, "x", e.now.Add(-9*time.Hour))
	sig.Status.Phase = agentopsv1alpha1.SignalRouted
	done := metav1.NewTime(e.now.UTC().Truncate(time.Second))
	sig.Status.CompletedAt = &done
	if err := e.c.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Create(context.Background(), sig); err != nil {
		t.Fatal(err)
	}
	e.reconcile("late")
	rec, ok := e.record("late")
	if !ok || rec.ExpiresAt == nil || !rec.ExpiresAt.Equal(done.Add(DefaultSignalTTLRouted)) {
		t.Fatalf("a Signal that just completed lives its full TTL: visible=%v expires=%v", ok, rec.ExpiresAt)
	}
}

func TestHousekeepingTTLOverrides(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t)
	e.r.TTLRouted = 6 * time.Hour
	sig := fxSignal("s", src, "x", e.now.Add(-time.Hour))
	sig.Status.Phase = agentopsv1alpha1.SignalRouted
	done := metav1.NewTime(e.now.Add(-7 * time.Hour))
	sig.Status.CompletedAt = &done
	if err := e.c.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Create(context.Background(), sig); err != nil {
		t.Fatal(err)
	}
	e.reconcile("s")
	if _, ok := e.record("s"); ok {
		t.Fatal("signalTtlRouted: 6h expires a Signal 7h past completion")
	}
}

// The write that makes a phase terminal is the one that starts the clock: the
// expiry is in the same update, from the consumer's own completion instant, and
// a write that leaves the signal live carries none.
func TestConsumerWritesTheExpiryInTheUpdateThatMakesThePhaseTerminal(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"), fxSignal("sig-1", src, "x", time.Now()))
	e.reconcile("sig-1")
	rec, ok := e.record("sig-1")
	if !ok || rec.Phase != state.SignalRouted || rec.CompletedAt == nil {
		t.Fatalf("want a routed signal, got %+v", rec)
	}
	if rec.ExpiresAt == nil || !rec.ExpiresAt.Equal(rec.CompletedAt.Add(DefaultSignalTTLRouted)) {
		t.Fatalf("expiresAt = %v, want completedAt + the Routed TTL", rec.ExpiresAt)
	}

	// a pass that waits (a full backlog) leaves the signal live, with no expiry
	objs := []client.Object{src, fxPipeline("ops", "alerts"), fxSignal("sig-2", src, "y", time.Now())}
	for i := 0; i < 50; i++ {
		objs = append(objs, pendingConversation(fmt.Sprintf("pending-%d", i)))
	}
	waiting := newSigEnv(t, objs...)
	waiting.reconcile("sig-2")
	live, _ := waiting.record("sig-2")
	if live.Terminal() || live.ExpiresAt != nil {
		t.Fatalf("a non-terminal write sets no expiry: %+v", live)
	}
}

// Expiry follows the phase the signal ends in, not a single constant.
func TestConsumerExpiryFollowsThePhaseItEndsIn(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t, src) // no Pipeline claims it: Dropped
	if err := e.c.Create(context.Background(), fxSignal("sig-1", src, "x", time.Now())); err != nil {
		t.Fatal(err)
	}
	e.reconcile("sig-1")
	rec, ok := e.record("sig-1")
	if !ok || rec.Phase != state.SignalDropped || rec.ExpiresAt == nil ||
		!rec.ExpiresAt.Equal(rec.CompletedAt.Add(DefaultSignalTTLDropped)) {
		t.Fatalf("a Dropped signal expires on the Dropped TTL: %+v", rec)
	}
}

func TestSignalDefaults(t *testing.T) {
	r := &SignalReconciler{}
	if r.retryDeadline() != time.Hour || r.maxPerSource() != 200 || r.concurrency() != 4 ||
		r.ttlFor(state.SignalRouted) != 8*time.Hour ||
		r.ttlFor(state.SignalDropped) != 4*time.Hour ||
		r.ttlFor(state.SignalFailed) != 72*time.Hour {
		t.Fatal("the six bounds default to 1h / 200 / 4 / 8h / 4h / 72h")
	}
}

func TestReconcileOfAMissingSignalIsANoOp(t *testing.T) {
	e := newSigEnv(t, fxSource("alerts"))
	e.reconcile("ghost")
}

// A pass that finds its source gone releases the orphan itself: no garbage
// collector is relied on, and the source's other signals go with it, from any
// phase.
func TestReconcileOfASignalWhoseSourceIsGoneReleasesTheSource(t *testing.T) {
	gone, kept := fxSource("gone"), fxSource("kept")
	terminal := fxSignal("done", gone, "d", time.Now())
	terminal.Status.Phase = agentopsv1alpha1.SignalRouted
	e := newSigEnv(t, kept, fxSignal("orphan", gone, "x", time.Now()), terminal,
		fxSignal("sibling", gone, "y", time.Now()), fxSignal("other", kept, "z", time.Now()))
	e.reconcile("orphan")
	for _, name := range []string{"orphan", "done", "sibling"} {
		if e.exists(name) {
			t.Errorf("%s belongs to a deleted source and must be released", name)
		}
	}
	if !e.exists("other") {
		t.Error("another source's signal is not touched")
	}
}

func TestHousekeepingAPassOverTheCapKicksTheOldestsOwnPass(t *testing.T) {
	src := fxSource("alerts")
	base := time.Now().Add(-time.Hour)
	e := newSigEnv(t, src, fxPipeline("ops", "alerts"),
		fxSignal("sig-0", src, "k0", base), fxSignal("sig-1", src, "k1", base.Add(time.Minute)),
		fxSignal("sig-2", src, "k2", base.Add(2*time.Minute)))
	e.r.MaxPerSource = 2
	e.r.kick = make(chan event.GenericEvent, 4)

	// sig-2 is the newest: its pass does not evict itself, it asks for the
	// oldest's pass, so the eviction goes through the work queue.
	e.reconcile("sig-2")
	select {
	case ev := <-e.r.kick:
		if ev.Object.GetName() != "sig-0" {
			t.Fatalf("kicked %s, want the oldest", ev.Object.GetName())
		}
	default:
		t.Fatal("the oldest's pass was not enqueued")
	}
	if e.signal("sig-0").Status.Phase != "" {
		t.Fatal("the pass over the cap must not write another Signal's status")
	}
}

func TestRollupPhaseWalksEveryClaimantStateCombination(t *testing.T) {
	st := []agentopsv1alpha1.ClaimantState{
		agentopsv1alpha1.ClaimantRouting, agentopsv1alpha1.ClaimantRouted,
		agentopsv1alpha1.ClaimantFailed, agentopsv1alpha1.ClaimantSkipped,
	}
	for _, a := range st {
		for _, b := range st {
			claimants := []agentopsv1alpha1.SignalClaimant{claimant("a", a), claimant("b", b)}
			var routing, routed bool
			for _, s := range []agentopsv1alpha1.ClaimantState{a, b} {
				routing = routing || s == agentopsv1alpha1.ClaimantRouting
				routed = routed || s == agentopsv1alpha1.ClaimantRouted
			}
			want := agentopsv1alpha1.SignalFailed
			switch {
			case routing && routed:
				want = agentopsv1alpha1.SignalPartiallyRouted
			case routing:
				want = agentopsv1alpha1.SignalPending
			case routed:
				want = agentopsv1alpha1.SignalRouted
			}
			if got := agentopsv1alpha1.RollupPhase(claimants); got != want {
				t.Errorf("(%s,%s): phase %s, want %s", a, b, got, want)
			}
		}
	}
}

func TestHousekeepingBackfillsCompletedAtFromTheObjectNotNow(t *testing.T) {
	src := fxSource("alerts")
	e := newSigEnv(t)
	// A terminal Signal written by an older build: no completedAt, finished
	// 9h ago. Its TTL clock must start there, not at this reconcile.
	sig := fxSignal("legacy", src, "x", e.now.Add(-9*time.Hour))
	sig.Status.Phase = agentopsv1alpha1.SignalRouted
	first := metav1.NewTime(e.now.Add(-9 * time.Hour))
	sig.Status.FirstAttemptAt = &first
	if err := e.c.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Create(context.Background(), sig); err != nil {
		t.Fatal(err)
	}
	e.reconcile("legacy")
	e.reconcile("legacy") // already expired: the second pass finds nothing
	if _, ok := e.record("legacy"); ok {
		t.Fatal("a legacy Signal already past its TTL must expire at once, not be given a fresh clock")
	}
}

// ---- the cooldown window behind the store ------------------------------------

// windowStore counts and can fail the Collection[CooldownWindow] operations
// recoverCooldown and recordCooldown drive: Get (the recovery read, and the
// read half of every Mutate-driven write) and Update/Create (the write
// half — one or the other, never both, per call to PutCooldownWindow).
type windowStore struct {
	state.Collection[state.CooldownWindow]
	gets, puts     int
	getErr, putErr error
}

func (w *windowStore) Get(ctx context.Context, key state.Key) (state.CooldownWindow, state.Revision, error) {
	w.gets++
	if w.getErr != nil {
		return state.CooldownWindow{}, "", w.getErr
	}
	return w.Collection.Get(ctx, key)
}

func (w *windowStore) Update(ctx context.Context, key state.Key, rev state.Revision, rec state.CooldownWindow) (state.Revision, error) {
	w.puts++
	if w.putErr != nil {
		return "", w.putErr
	}
	return w.Collection.Update(ctx, key, rev, rec)
}

func (w *windowStore) Create(ctx context.Context, key state.Key, rec state.CooldownWindow) (state.CooldownWindow, state.Revision, error) {
	w.puts++
	if w.putErr != nil {
		return state.CooldownWindow{}, "", w.putErr
	}
	return w.Collection.Create(ctx, key, rec)
}

func windowEnv(t *testing.T, objs ...client.Object) (*sigEnv, *windowStore) {
	t.Helper()
	e := newSigEnv(t, objs...)
	w := &windowStore{Collection: e.r.CooldownWindows}
	e.r.CooldownWindows = w
	return e, w
}

// The window is read once per process per source (recoverCooldown's cache),
// and written from the admission that spends an id — one Create for the
// first admission against a source with nothing recorded, one Update for
// each after. Every write carries its own CAS read (Mutate's Get), so the
// collection's Get is called once for the recovery plus once per write.
func TestConsumerReadsTheWindowOncePerSourceAndWritesOnEachAdmission(t *testing.T) {
	src := fxSource("alerts")
	e, w := windowEnv(t, src, fxPipeline("ops", "alerts"),
		fxSignal("a", src, "id-a", time.Now()), fxSignal("b", src, "id-b", time.Now()), fxSignal("c", src, "id-c", time.Now()))
	for _, n := range []string{"a", "b", "c"} {
		e.reconcile(n)
	}
	if w.gets != 4 {
		t.Fatalf("Get called %d times, want one recovery read plus one per write (4)", w.gets)
	}
	if w.puts != 3 {
		t.Fatalf("Update/Create called %d times, want once per admission", w.puts)
	}
}

// A window that cannot be read is not an empty one: admitting against nothing
// would re-open conversations for ids still inside theirs, so the pass fails
// and is repeated, creating nothing.
func TestConsumerRepeatsThePassWhenTheWindowCannotBeRecovered(t *testing.T) {
	src := fxSource("alerts")
	e, w := windowEnv(t, src, fxPipeline("ops", "alerts"), fxSignal("a", src, "id-a", time.Now()))
	w.getErr = errors.New("store unavailable")
	if _, err := e.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: sigNS, Name: "a"}}); err == nil {
		t.Fatal("an unreadable window fails the pass")
	}
	if len(e.conversations()) != 0 {
		t.Fatal("nothing is routed against an unread window")
	}
	w.getErr = nil
	e.reconcile("a")
	if got := e.signal("a").Status.Phase; got != agentopsv1alpha1.SignalRouted {
		t.Fatalf("the repeated pass routes, got %s", got)
	}
}

// A window that cannot be written is logged and never fatal: suppression still
// holds in memory, and failing the pass would trade a duplicate investigation
// for a stuck signal.
func TestConsumerCarriesOnWhenTheWindowCannotBeWritten(t *testing.T) {
	src := fxSource("alerts")
	e, w := windowEnv(t, src, fxPipeline("ops", "alerts"),
		fxSignal("a", src, "same", time.Now()), fxSignal("b", src, "same", time.Now().Add(time.Second)))
	w.putErr = errors.New("store unavailable")
	e.reconcile("a")
	e.reconcile("b")
	if got := e.signal("a").Status.Phase; got != agentopsv1alpha1.SignalRouted {
		t.Fatalf("a failed window write must not fail the pass, got %s", got)
	}
	if got := e.signal("b"); got.Status.Reason != agentopsv1alpha1.SignalDropCooldown {
		t.Fatalf("suppression holds in memory without the write, got %+v", got.Status)
	}
}

// A deleted source: the SignalSource reconciler releases its signals from any
// phase and clears its window, with no garbage collector involved.
func TestSignalSourceReconcilerReleasesADeletedSource(t *testing.T) {
	gone := fxSource("gone")
	terminal := fxSignal("done", gone, "d", time.Now())
	terminal.Status.Phase = agentopsv1alpha1.SignalFailed
	e := newSigEnv(t, fxSource("kept"), fxSignal("live", gone, "x", time.Now()), terminal,
		fxSignal("other", fxSource("kept"), "z", time.Now()))
	rc := &SignalSourceReconciler{Client: e.c, Signals: e.r.Signals, Cooldowns: e.r.CooldownWindows}
	if _, err := rc.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: sigNS, Name: "gone"}}); err != nil {
		t.Fatal(err)
	}
	if e.exists("live") || e.exists("done") {
		t.Fatal("every signal of the deleted source is released, whatever its phase")
	}
	if !e.exists("other") {
		t.Fatal("another source's signal is untouched")
	}
}
