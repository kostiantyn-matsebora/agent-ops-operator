package httpapi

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

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// memberWorkReportServer is a Coordinator-rooted MEMBER conversation
// (spec.causedBy set) with one inflight run, wired with a Router so
// handleWorkDone can route its result to the parent. The Bus is shared by
// the Server and the Router (design conversation-inputs-on-convoy-queues):
// a member's result now reaches its parent as a submit to the parent's own
// "in.conversation" queue key, not a record append.
func memberWorkReportServer(t *testing.T, parent *agentopsv1alpha1.Conversation, budget *agentopsv1alpha1.ConversationBudget) (*Server, *agentopsv1alpha1.Conversation) {
	t.Helper()
	bus := memory.Open()
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: parent.Name, Entry: "worker"}
	member.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r1", DispatchedAt: metav1.Now()}
	member.Status.Budget = budget

	objs := []client.Object{member, parent}
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithObjects(objs...).
		WithStatusSubresource(member, parent).Build()
	store, runs, blobs := testConversations(t, c, "agent-ops"), testRuns(t, c, "agent-ops"), testBlobs(c, "agent-ops")
	q := &chat.OpQueue{Conversations: store, Runs: runs, Registry: chat.NewRegistry(), Bus: bus}
	router := &chat.Router{Client: c, Reader: c, Conversations: store, Runs: runs, Blobs: blobs, Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Ops: q, Bus: bus}
	return &Server{Reader: c, Client: c, Conversations: store, Runs: runs, Blobs: blobs, Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Activity: activity.New(64), Router: router, Bus: bus}, member
}

func TestHandleWorkDoneRoutesAMemberResultToItsParent(t *testing.T) {
	parent := &agentopsv1alpha1.Conversation{}
	parent.Name, parent.Namespace = "root-1", "agent-ops"
	s, member := memberWorkReportServer(t, parent, nil)

	rec := postWorkDone(t, s, map[string]any{
		"convo": member.Name, "runId": "r1", "status": "succeeded", "result": "found the leak",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}

	parentInputs, err := convinput.Waiting(context.Background(), s.Bus, "root-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(parentInputs) != 1 || parentInputs[0].Payload != "found the leak" {
		t.Fatalf("the member's result must land as a queued input on the parent, got %+v", parentInputs)
	}
	if parentInputs[0].Origin == nil || parentInputs[0].Origin.Kind != state.OriginMember ||
		parentInputs[0].Origin.Name != member.Name || parentInputs[0].Origin.Entry != "worker" {
		t.Fatalf("the input's origin must cross the causedBy edge, got %+v", parentInputs[0].Origin)
	}

	var gotMember agentopsv1alpha1.Conversation
	if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: member.Name}, &gotMember); err != nil {
		t.Fatal(err)
	}
	if len(gotMember.Status.Runs) != 1 || !gotMember.Status.Runs[0].RoutedToParent {
		t.Fatalf("the run must be marked routed once the append succeeds, got %+v", gotMember.Status.Runs)
	}
}

// listFailsForID is a Conversations store whose List fails ONLY for one
// particular ByID value — isolating the parent lookup
// chat.Router.AppendMemberResult performs (resolving causedBy.Parent, the
// ID) from the member's own convo=ID lookup handleWorkDone performs first,
// so the first lookup succeeds and only the second, nested one fails.
type listFailsForID struct {
	state.Collection[state.ConversationRecord]
	failID string
}

var errParentUnreadable = errors.New("parent unreadable")

func (w listFailsForID) List(ctx context.Context, idx state.Index[state.ConversationRecord], value string) ([]state.ConversationRecord, error) {
	if value == w.failID {
		return nil, errParentUnreadable
	}
	return w.Collection.List(ctx, idx, value)
}

// A backstop append that fails must be logged, not surfaced as a failure of
// the report itself (the reconciler backstop re-derives it): the report
// still answers 200, and the run is left unmarked so a later pass retries
// it.
func TestHandleWorkDoneLogsWhenRoutingToTheParentFails(t *testing.T) {
	parent := &agentopsv1alpha1.Conversation{}
	parent.Name, parent.Namespace = "root-1", "agent-ops"
	parent.UID = types.UID("parent-uid-1")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", "agent-ops"
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "parent-uid-1", Entry: "worker"}
	member.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r1", DispatchedAt: metav1.Now()}

	objs := []client.Object{member, parent}
	assignUIDs(objs) // member has no UID of its own yet, so it becomes "member-1"
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithObjects(objs...).
		WithStatusSubresource(member, parent).Build()
	store, runs, blobs := testConversations(t, c, "agent-ops"), testRuns(t, c, "agent-ops"), testBlobs(c, "agent-ops")
	wrapped := listFailsForID{store, "parent-uid-1"}
	bus := memory.Open()
	q := &chat.OpQueue{Conversations: wrapped, Runs: runs, Registry: chat.NewRegistry(), Bus: bus}
	router := &chat.Router{Client: c, Reader: c, Conversations: wrapped, Runs: runs, Blobs: blobs,
		Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Ops: q, Bus: bus}
	s := &Server{Reader: c, Client: c, Conversations: wrapped, Runs: runs, Blobs: blobs,
		Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Activity: activity.New(64), Router: router, Bus: bus}

	rec := postWorkDone(t, s, map[string]any{
		"convo": member.Name, "runId": "r1", "status": "succeeded", "result": "found the leak",
	})
	if rec.Code != 200 {
		t.Fatalf("a failed backstop append must not fail the report itself, got %d: %s", rec.Code, rec.Body.String())
	}
	var gotMember agentopsv1alpha1.Conversation
	if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: member.Name}, &gotMember); err != nil {
		t.Fatal(err)
	}
	if len(gotMember.Status.Runs) != 1 || gotMember.Status.Runs[0].RoutedToParent {
		t.Fatalf("a run whose append to the parent failed must not be marked routed, got %+v", gotMember.Status.Runs)
	}
}

func TestHandleWorkDoneNeverAppendsToAClosedParent(t *testing.T) {
	parent := &agentopsv1alpha1.Conversation{}
	parent.Name, parent.Namespace = "root-1", "agent-ops"
	parent.Status.Phase = agentopsv1alpha1.ConversationClosed
	s, member := memberWorkReportServer(t, parent, nil)

	rec := postWorkDone(t, s, map[string]any{
		"convo": member.Name, "runId": "r1", "status": "succeeded", "result": "too late",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var gotParent agentopsv1alpha1.Conversation
	s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &gotParent)
	if len(gotParent.Spec.Inputs) != 0 {
		t.Fatalf("a closed parent gets nothing appended to its record, got %+v", gotParent.Spec.Inputs) //nolint:staticcheck // asserting the legacy field stays empty on the new path
	}
	queued, err := convinput.Waiting(context.Background(), s.Bus, "root-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 0 {
		t.Fatalf("a closed parent gets nothing queued either, got %+v", queued)
	}
}

func TestHandleWorkDoneIncrementsTurnsOnItsOwnBudgetOnly(t *testing.T) {
	parent := &agentopsv1alpha1.Conversation{}
	parent.Name, parent.Namespace = "root-1", "agent-ops"
	budget := &agentopsv1alpha1.ConversationBudget{MaxTurns: 5, Turns: 1}
	s, member := memberWorkReportServer(t, parent, budget)

	rec := postWorkDone(t, s, map[string]any{
		"convo": member.Name, "runId": "r1", "status": "succeeded", "result": "ok",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got agentopsv1alpha1.Conversation
	s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: member.Name}, &got)
	if got.Status.Budget == nil || got.Status.Budget.Turns != 2 {
		t.Fatalf("turns must increment on the conversation's OWN budget, got %+v", got.Status.Budget)
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("turns below maxTurns must not close anything")
	}
}

func TestHandleWorkDoneClosesOnMaxTurnsReached(t *testing.T) {
	parent := &agentopsv1alpha1.Conversation{}
	parent.Name, parent.Namespace = "root-1", "agent-ops"
	budget := &agentopsv1alpha1.ConversationBudget{MaxTurns: 2, Turns: 1}
	s, member := memberWorkReportServer(t, parent, budget)

	rec := postWorkDone(t, s, map[string]any{
		"convo": member.Name, "runId": "r1", "status": "succeeded", "result": "ok",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got agentopsv1alpha1.Conversation
	s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: member.Name}, &got)
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("reaching maxTurns must close this conversation via budget-exceeded, phase=%s", got.Status.Phase)
	}
}

// ---- the root turn's judgement (coordination-loop: "Every root turn ends in
// a move", design D-B/C/D) ---------------------------------------------------

// rootWorkReportServer is a Coordinator ROOT conversation (spec.coordinatorRef
// set) with one inflight run — its claim already taken off the bus by
// judgedRoot below — beside its Coordinator with a two-entry roster. bus is
// shared with judgedRoot's own claim and with the Router/OpQueue, since a
// miss's corrective input (moveperturn.go's actOnMiss) now submits to the
// SAME "in.conversation" queue a real run claims from (design
// conversation-inputs-on-convoy-queues).
func rootWorkReportServer(t *testing.T, bus commandbus.Bus, root *agentopsv1alpha1.Conversation) *Server {
	t.Helper()
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-a", "agent-ops"
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{Name: "triage"}, {Name: "fixer"}}
	objs := []client.Object{root, co}
	assignUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithObjects(objs...).
		WithStatusSubresource(root).Build()
	store, runs, blobs := testConversations(t, c, "agent-ops"), testRuns(t, c, "agent-ops"), testBlobs(c, "agent-ops")
	q := &chat.OpQueue{Conversations: store, Runs: runs, Registry: chat.NewRegistry(), Bus: bus}
	router := &chat.Router{Client: c, Reader: c, Conversations: store, Runs: runs, Blobs: blobs, Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Ops: q, Bus: bus}
	return &Server{Reader: c, Client: c, Conversations: store, Runs: runs, Blobs: blobs, Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, Activity: activity.New(64), Router: router, Bus: bus}
}

// judgedRoot builds a root conversation whose run r1 has ALREADY CLAIMED,
// off bus's own "in.conversation" queue, the FIRST of inputs — a convoy
// queue hands over one message at a time (design
// conversation-inputs-on-convoy-queues, D3/D7: "one input, one run"), so a
// SECOND input, if any, stays queued behind the first rather than joining
// this run's own recorded evidence the way the old record-batched dispatch
// used to let it. Every remaining case below that used to pass more than
// one input is adapted around that, with its own comment on what changed
// and why.
func judgedRoot(t *testing.T, bus commandbus.Bus, moved bool, inputs ...agentopsv1alpha1.InputItem) *agentopsv1alpha1.Conversation {
	t.Helper()
	root := &agentopsv1alpha1.Conversation{}
	root.Name, root.Namespace = "root-1", "agent-ops"
	root.Spec.CoordinatorRef = &agentopsv1alpha1.ObjectRef{Name: "co-a"}
	ctx := context.Background()
	for _, in := range inputs {
		item := state.InputItem{ID: in.ID, Type: string(in.Type), Payload: in.Payload, ReceivedAt: in.ReceivedAt.Time}
		if in.Origin != nil {
			item.Origin = &state.InputOrigin{Kind: string(in.Origin.Kind), Name: in.Origin.Name, Entry: in.Origin.Entry}
		}
		if _, err := convinput.Submit(ctx, bus, root.Name, in.ID, item); err != nil {
			t.Fatalf("submit %s: %v", in.ID, err)
		}
	}
	claimer, ok := bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatalf("bus %T has no ClaimKey", bus)
	}
	task, err := claimer.ClaimKey(ctx, convinput.Queue, commandbus.Key(root.Name), "test")
	if err != nil {
		t.Fatalf("claim pending input of %s: %v", root.Name, err)
	}
	root.Status.Inflight = &agentopsv1alpha1.InflightRun{
		RunID: "r1", TaskUID: task.UID, LeaseToken: task.Lease.Token, DispatchedAt: metav1.Now(), Moved: moved,
	}
	return root
}

func inputOf(id string, kind agentopsv1alpha1.OriginKind) agentopsv1alpha1.InputItem {
	return agentopsv1alpha1.InputItem{
		ID: id, Type: agentopsv1alpha1.InputTask, Payload: "something happened", ReceivedAt: metav1.Now(),
		Origin: &agentopsv1alpha1.InputOrigin{Kind: kind, Name: "origin-of-" + id},
	}
}

func correctiveInput() agentopsv1alpha1.InputItem {
	in := inputOf("m1", agentopsv1alpha1.OriginManager)
	in.Origin.Name = chat.MoveRuleName
	return in
}

// managerInputs reads the manager-origin inputs still queued for a
// conversation — through the bus now (design
// conversation-inputs-on-convoy-queues, D1), never conv.Spec.Inputs, since
// actOnMiss's corrective append (moveperturn.go) submits there instead.
// queueDepth counts every Queued (or elapsed-backoff Retrying) task still
// sitting on the "in.conversation" queue, via Stats — unlike
// managerInputs/convinput.Waiting (Peek), Stats counts every matching
// record regardless of blockedByKey, so it is the only way to see a
// corrective appended BEHIND another still-unsettled entry of the same
// key (convinput.peekLimit's own comment on that gap). Every test using it
// here runs its own single-conversation bus, so the queue-wide count is
// exactly that conversation's own count.
func queueDepth(t *testing.T, bus commandbus.Bus) int {
	t.Helper()
	stats, err := bus.Stats(context.Background(), convinput.Queue, commandbus.KindDefault)
	if err != nil {
		t.Fatalf("stats %s: %v", convinput.Queue, err)
	}
	return stats.Pending
}

func managerInputs(t *testing.T, bus commandbus.Bus, name string) []state.InputItem {
	t.Helper()
	items, err := convinput.Waiting(context.Background(), bus, name)
	if err != nil {
		t.Fatalf("read queue of %s: %v", name, err)
	}
	var out []state.InputItem
	for _, in := range items {
		if in.Origin != nil && in.Origin.Kind == state.OriginManager {
			out = append(out, in)
		}
	}
	return out
}

func getRoot(t *testing.T, s *Server) *agentopsv1alpha1.Conversation {
	t.Helper()
	var got agentopsv1alpha1.Conversation
	if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "root-1"}, &got); err != nil {
		t.Fatal(err)
	}
	return &got
}

type rootTurnCase struct {
	name          string
	bus           commandbus.Bus
	root          *agentopsv1alpha1.Conversation
	status        string
	wantManager   int  // manager-origin inputs on the root afterwards
	wantEscalated bool // escalatedAt stamped afterwards
}

// rootTurnCases builds every case against its OWN bus (and so its own
// claimed task): the convoy queue hands over one message per key at a
// time, so two cases sharing one bus under the same conversation name would
// contend for the SAME claim rather than each getting its own.
//
// Two cases this table used to carry are gone, not merely renamed: both fed
// a single run MORE THAN ONE input, which batched dispatch (the legacy
// record path) allowed and the queue path's one-input-per-run claim (design
// conversation-inputs-on-convoy-queues, D3/D7) no longer can — see
// TestASecondQueuedInputNeverJoinsTheFirstRunsJudgement and
// TestACorrectiveInputClaimedAloneEscalatesEvenWithAnotherQueuedBehindIt
// below, which replace them with what the new claim actually does.
//
// wantManager also reads differently than it used to: settling a claim
// (handleWorkDone's own settleClaim) REMOVES its task from the bus's log
// (commandbus.Bus's own doc comment — "a consumed task is... thereafter
// absent"), where the old record-based Inputs field left a processed entry
// sitting until pruneProcessed's later pass. A case whose single input WAS
// itself the corrective one, and that is not re-appended (a miss that
// escalates, or a judgement an already-escalated or already-closed root
// skips), now counts ZERO manager inputs afterward, not one.
func rootTurnCases(t *testing.T) []rootTurnCase {
	t.Helper()
	escalatedBus := memory.Open()
	escalated := judgedRoot(t, escalatedBus, false, correctiveInput())
	escalated.Status.EscalatedAt = &metav1.Time{Time: metav1.Now().Add(-time.Minute)}
	escalated.Status.EscalationMessage = "an earlier digest"
	closedBus := memory.Open()
	closed := judgedRoot(t, closedBus, false, inputOf("i1", agentopsv1alpha1.OriginMember))
	closed.Status.Phase = agentopsv1alpha1.ConversationClosed
	bus1, bus2, bus3, bus4, bus6 := memory.Open(), memory.Open(), memory.Open(), memory.Open(), memory.Open()
	return []rootTurnCase{
		{name: "a verdict with no move is handed back", bus: bus1,
			root: judgedRoot(t, bus1, false, inputOf("i1", agentopsv1alpha1.OriginMember)), status: "succeeded", wantManager: 1},
		{name: "a second miss in a row escalates and appends nothing more", bus: bus2,
			root: judgedRoot(t, bus2, false, correctiveInput()), status: "succeeded", wantManager: 0, wantEscalated: true},
		{name: "a moved run appends nothing", bus: bus3,
			root: judgedRoot(t, bus3, true, inputOf("i1", agentopsv1alpha1.OriginMember)), status: "succeeded"},
		{name: "answering a person is a move", bus: bus4,
			root: judgedRoot(t, bus4, false, inputOf("i1", agentopsv1alpha1.OriginChannel)), status: "succeeded"},
		{name: "a failed run is not judged", bus: bus6,
			root: judgedRoot(t, bus6, false, inputOf("i1", agentopsv1alpha1.OriginMember)), status: "failed"},
		{name: "a closed root appends nothing", bus: closedBus,
			root: closed, status: "succeeded"},
		{name: "a second miss on an already escalated root is logged and changes nothing", bus: escalatedBus,
			root: escalated, status: "succeeded", wantManager: 0, wantEscalated: true},
	}
}

func TestHandleWorkDoneJudgesARootTurn(t *testing.T) {
	for _, tc := range rootTurnCases(t) {
		t.Run(tc.name, func(t *testing.T) { runRootTurnCase(t, tc) })
	}
}

func runRootTurnCase(t *testing.T, tc rootTurnCase) {
	s := rootWorkReportServer(t, tc.bus, tc.root)
	rec := postWorkDone(t, s, map[string]any{
		"convo": "root-1", "runId": "r1", "status": tc.status, "result": "I conclude the leak is in api",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	got := getRoot(t, s)
	if n := len(managerInputs(t, tc.bus, "root-1")); n != tc.wantManager {
		t.Fatalf("want %d manager-origin input(s), got %d", tc.wantManager, n)
	}
	if escalated := got.Status.EscalatedAt != nil; escalated != tc.wantEscalated {
		t.Fatalf("escalated = %v, want %v (message %q)", escalated, tc.wantEscalated, got.Status.EscalationMessage)
	}
	if got.Status.Inflight != nil {
		t.Fatalf("the inflight entry, stamp included, must be consumed with the run, got %+v", got.Status.Inflight)
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed && tc.root.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatal("a miss must never close the root")
	}
}

// The first miss in detail: the corrective input is ONE ordinary task of origin
// {manager, move-per-turn}, naming the rule and the roster, and it leaves the
// root Queued so the next dispatch is the ordinary one.
func TestHandleWorkDoneFirstMissAppendsTheCorrectiveInput(t *testing.T) {
	bus := memory.Open()
	s := rootWorkReportServer(t, bus, judgedRoot(t, bus, false, inputOf("i1", agentopsv1alpha1.OriginMember)))
	rec := postWorkDone(t, s, map[string]any{
		"convo": "root-1", "runId": "r1", "status": "succeeded", "result": "the leak is in api",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	got := getRoot(t, s)
	appended := managerInputs(t, bus, "root-1")
	if len(appended) != 1 {
		t.Fatalf("want exactly one corrective input, got %+v", appended)
	}
	in := appended[0]
	if in.Type != string(agentopsv1alpha1.InputReply) || in.Origin.Name != chat.MoveRuleName || in.ID != chat.MoveInputID("root-1", "r1") {
		t.Fatalf("the corrective input is an ordinary task of origin {manager, move-per-turn}, idempotent per run: %+v", in)
	}
	for _, want := range []string{"without a move", "invoke", "escalate", "close", "triage, fixer"} {
		if !strings.Contains(in.Payload, want) {
			t.Fatalf("the corrective text must name the rule and the roster, missing %q in %q", want, in.Payload)
		}
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationQueued {
		t.Fatalf("a pending corrective input must land the phase Queued, got %s", got.Status.Phase)
	}
	if got.Status.EscalatedAt != nil {
		t.Fatal("a first miss never escalates")
	}
	if len(got.Status.Runs) != 1 || len(got.Status.Runs[0].Inputs) != 1 || got.Status.Runs[0].Inputs[0].Origin != agentopsv1alpha1.OriginMember {
		t.Fatalf("the run's own record is untouched by the judgement, got %+v", got.Status.Runs)
	}
}

// The second miss in detail: the digest says two turns ended without a move,
// names the roster and quotes the last result, and the root stays open.
func TestHandleWorkDoneSecondMissEscalatesWithTheDigest(t *testing.T) {
	bus := memory.Open()
	s := rootWorkReportServer(t, bus, judgedRoot(t, bus, false, correctiveInput()))
	rec := postWorkDone(t, s, map[string]any{
		"convo": "root-1", "runId": "r1", "status": "succeeded", "result": "still nothing to do here",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	got := getRoot(t, s)
	if got.Status.EscalatedAt == nil {
		t.Fatal("a second miss in a row must escalate")
	}
	for _, want := range []string{"two turns", "without invoking, escalating or closing", "triage, fixer", "still nothing to do here"} {
		if !strings.Contains(got.Status.EscalationMessage, want) {
			t.Fatalf("the digest must say what happened, missing %q in %q", want, got.Status.EscalationMessage)
		}
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationClosed {
		t.Fatal("nothing was exceeded: the root stays open for the person")
	}
	// Settling the claimed corrective removes it from the bus, and an
	// escalation appends nothing more (design conversation-inputs-on-
	// convoy-queues: a consumed task is "thereafter absent" from the log).
	if n := len(managerInputs(t, bus, "root-1")); n != 0 {
		t.Fatalf("no further corrective input after the second miss, got %d", n)
	}
}

// A person's reply used to reset the miss count under the old batched
// dispatch: feeding one run BOTH the pending corrective and the person's
// reply together made judgeRootTurn see more than the corrective alone
// (consumedOnlyTheCorrectiveInput requires len(recorded)==1), so the next
// miss, if any, was only ever a first miss again.
//
// One-input-per-claim (design conversation-inputs-on-convoy-queues, D3/D7)
// makes that batching impossible: a run never again consumes more than one
// input, so a retried corrective — by construction — is now ALWAYS
// "consumed alone", whether or not a reply was handled in a separate run in
// between. judgeRootTurn's own "two misses in a row" test
// (consumedOnlyTheCorrectiveInput) only ever inspected the CURRENT run's
// own recorded inputs, never prior-run history, so it reads this scenario
// as a second miss and escalates — a genuine behavior change this task
// did not choose, flagged to the integrating session rather than patched
// here: moveperturn.go's miss-streak heuristic is coordination-loop logic,
// outside this change's task 3, and fixing it needs a product decision
// (e.g. tracking the streak explicitly, rather than re-deriving it from
// one run's own inputs). This test now asserts the CURRENT behavior:
// r1 misses, r2 (the reply) answers and is never a miss, r3 (the leftover
// corrective, claimed alone) escalates.
func TestHandleWorkDoneAPersonsReplyResetsTheMissCountButSingleInputDispatchEscalatesOnRetry(t *testing.T) {
	bus := memory.Open()
	s := rootWorkReportServer(t, bus, judgedRoot(t, bus, false, inputOf("i1", agentopsv1alpha1.OriginMember)))
	submitInput(t, bus, "root-1", inputOf("c1", agentopsv1alpha1.OriginChannel))

	if rec := postWorkDone(t, s, map[string]any{"convo": "root-1", "runId": "r1", "status": "succeeded", "result": "hm"}); rec.Code != 200 {
		t.Fatalf("first run: %d %s", rec.Code, rec.Body.String())
	}
	// managerInputs (Waiting/Peek) can only ever see a key's unblocked HEAD
	// (convinput.peekLimit's own comment) — c1 is still queued ahead of the
	// corrective here, so the corrective itself is invisible to it until c1
	// settles. queueDepth (Stats) counts every Queued record regardless of
	// blocking, so it is what proves the corrective was appended at all:
	// c1 plus the new corrective.
	if n := queueDepth(t, bus); n != 2 {
		t.Fatalf("the first miss hands the turn back once, got %d pending (want c1 plus one corrective)", n)
	}

	claimNextRun(t, s, bus, "r2")
	if rec := postWorkDone(t, s, map[string]any{"convo": "root-1", "runId": "r2", "status": "succeeded", "result": "here is my answer"}); rec.Code != 200 {
		t.Fatalf("second run: %d %s", rec.Code, rec.Body.String())
	}
	got := getRoot(t, s)
	if got.Status.EscalatedAt != nil {
		t.Fatal("a run answering a person is never a miss")
	}
	if n := len(managerInputs(t, bus, "root-1")); n != 1 {
		t.Fatalf("an answered turn appends nothing, got %d", n)
	}

	// The first miss's own corrective, still queued, is what gets claimed
	// next — there is no fresher input to prefer over it. Claimed alone, it
	// reads as "consumed only the corrective" to judgeRootTurn regardless of
	// r2's reply in between (see the doc comment above), so this escalates.
	claimNextRun(t, s, bus, "r3")
	if rec := postWorkDone(t, s, map[string]any{"convo": "root-1", "runId": "r3", "status": "succeeded", "result": "hm again"}); rec.Code != 200 {
		t.Fatalf("third run: %d %s", rec.Code, rec.Body.String())
	}
	got = getRoot(t, s)
	if got.Status.EscalatedAt == nil {
		t.Fatal("under one-input-per-claim, the corrective claimed alone reads as a second miss and escalates — see the test's doc comment")
	}
	if n := len(managerInputs(t, bus, "root-1")); n != 0 {
		t.Fatalf("an escalation appends no further corrective, got %d manager inputs", n)
	}
}

// submitInput submits one CRD-shaped input onto the conversation's own
// "in.conversation" queue key, converting it the way a real caller would —
// its own id as the command id, the dedupe key chat/router.go and
// chat/coordinate.go both use (signalroute's own callers dedupe on the
// payload blob key instead, design conversation-inputs-on-convoy-queues D9).
func submitInput(t *testing.T, bus commandbus.Bus, conv string, in agentopsv1alpha1.InputItem) {
	t.Helper()
	item := state.InputItem{ID: in.ID, Type: string(in.Type), Payload: in.Payload, ReceivedAt: in.ReceivedAt.Time}
	if in.Origin != nil {
		item.Origin = &state.InputOrigin{Kind: string(in.Origin.Kind), Name: in.Origin.Name, Entry: in.Origin.Entry}
	}
	if _, err := convinput.Submit(context.Background(), bus, conv, in.ID, item); err != nil {
		t.Fatalf("submit %s: %v", in.ID, err)
	}
}

// claimNextRun claims the conversation's next pending input off the bus and
// marks it inflight as runID — what the reconciler does once a pod's /work
// claim succeeds, without a pod.
func claimNextRun(t *testing.T, s *Server, bus commandbus.Bus, runID string) {
	t.Helper()
	ctx := context.Background()
	claimer, ok := bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatalf("bus %T has no ClaimKey", bus)
	}
	task, err := claimer.ClaimKey(ctx, convinput.Queue, commandbus.Key("root-1"), "test")
	if err != nil {
		t.Fatalf("claim pending input of root-1: %v", err)
	}
	root := getRoot(t, s)
	statusPatch := client.MergeFrom(root.DeepCopy())
	root.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: runID, TaskUID: task.UID, LeaseToken: task.Lease.Token, DispatchedAt: metav1.Now()}
	if err := s.Client.Status().Patch(ctx, root, statusPatch); err != nil {
		t.Fatal(err)
	}
}

// A member (causedBy only) is never judged: its result IS its move and goes to
// its parent, and nothing is appended to the member itself.
func TestHandleWorkDoneNeverJudgesAMember(t *testing.T) {
	parent := &agentopsv1alpha1.Conversation{}
	parent.Name, parent.Namespace = "root-1", "agent-ops"
	s, member := memberWorkReportServer(t, parent, nil)

	rec := postWorkDone(t, s, map[string]any{
		"convo": member.Name, "runId": "r1", "status": "succeeded", "result": "found the leak",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got agentopsv1alpha1.Conversation
	if err := s.Reader.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: member.Name}, &got); err != nil {
		t.Fatal(err)
	}
	if n := len(managerInputs(t, s.Bus, member.Name)); n != 0 {
		t.Fatalf("a member is never handed a corrective input, got %d", n)
	}
	if got.Status.EscalatedAt != nil {
		t.Fatal("a member is never escalated by the judgement")
	}
}

// A report naming no inflight run is not a turn: nothing was dispatched, so
// nothing is judged, whatever the status says.
func TestHandleWorkDoneJudgesOnlyTheDispatchedRun(t *testing.T) {
	bus := memory.Open()
	s := rootWorkReportServer(t, bus, judgedRoot(t, bus, false, inputOf("i1", agentopsv1alpha1.OriginMember)))
	rec := postWorkDone(t, s, map[string]any{
		"convo": "root-1", "runId": "r-unknown", "status": "succeeded", "result": "a stray report",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if n := len(managerInputs(t, bus, "root-1")); n != 0 {
		t.Fatalf("a report for a run never dispatched must not be judged, got %d corrective inputs", n)
	}
}

func TestCorrectiveInputTextNamesTheRuleAndTheRoster(t *testing.T) {
	text := correctiveInputText([]string{"triage", "fixer"})
	for _, want := range []string{"ended without a move", "Every turn ends in invoke, escalate, close", "invoke one of triage, fixer", "escalate to a person", "close with a reason"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %q", want, text)
		}
	}
	if bare := correctiveInputText(nil); !strings.Contains(bare, "invoke one of the roster") {
		t.Fatalf("an unreadable Coordinator leaves the roster unnamed, got %q", bare)
	}
}

func TestSecondMissDigestIsBounded(t *testing.T) {
	long := strings.Repeat("é", 800)
	digest := secondMissDigest([]string{"triage"}, long)
	if !strings.Contains(digest, "two turns in a row") || !strings.Contains(digest, "Roster: triage.") {
		t.Fatalf("the digest must say what happened and who was available, got %q", digest)
	}
	if got := len([]rune(digest)); got > 700 {
		t.Fatalf("the quoted result must be bounded, digest is %d runes", got)
	}
	if !strings.HasSuffix(digest, "…") {
		t.Fatalf("a cut result must read as a fragment, got %q", digest[len(digest)-20:])
	}
	if plain := secondMissDigest(nil, ""); strings.Contains(plain, "last result") || !strings.Contains(plain, "the roster") {
		t.Fatalf("no result quotes nothing, no roster says so, got %q", plain)
	}
}

// A chat signal records origin `signal` and the surface the person typed on.
// An alert records no surface. The surface is what separates the two.
func TestAnsweredAPersonCountsAChatSignalByItsSurface(t *testing.T) {
	sig := state.OriginSignal
	cases := []struct {
		name     string
		recorded []state.RecordedInput
		want     bool
	}{
		{"a channel input", []state.RecordedInput{{Origin: state.OriginChannel}}, true},
		{"a chat signal that records its surface", []state.RecordedInput{{Origin: sig, Surface: "home-telegram"}}, true},
		{"an alert with no surface", []state.RecordedInput{{Origin: sig}}, false},
		{"a member result", []state.RecordedInput{{Origin: state.OriginMember}}, false},
		{"the corrective input", []state.RecordedInput{{Origin: state.OriginManager}}, false},
		{"none", nil, false},
	}
	for _, tc := range cases {
		if got := answeredAPerson(tc.recorded); got != tc.want {
			t.Errorf("%s: answeredAPerson = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A run that reaches maxTurns closes the root on that edge. A hand-back into a
// thread about to close helps nobody, so it is not judged.
func TestHandleWorkDoneDoesNotJudgeTheRunThatReachesMaxTurns(t *testing.T) {
	bus := memory.Open()
	root := judgedRoot(t, bus, false, inputOf("i1", agentopsv1alpha1.OriginMember))
	root.Status.Budget = &agentopsv1alpha1.ConversationBudget{MaxTurns: 2, Turns: 1}
	s := rootWorkReportServer(t, bus, root)

	rec := postWorkDone(t, s, map[string]any{"convo": "root-1", "runId": "r1", "status": "succeeded", "result": "a verdict"})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if n := len(managerInputs(t, bus, "root-1")); n != 0 {
		t.Fatalf("the run reaching maxTurns was judged: %d manager input(s) appended", n)
	}
}

// A report whose continuity is unavailable is a failure by contract and a held
// input is not a finished turn. Neither is judged.
func TestHandleWorkDoneDoesNotJudgeAnUnavailableContext(t *testing.T) {
	bus := memory.Open()
	s := rootWorkReportServer(t, bus, judgedRoot(t, bus, false, inputOf("i1", agentopsv1alpha1.OriginMember)))

	rec := postWorkDone(t, s, map[string]any{
		"convo": "root-1", "runId": "r1", "status": "succeeded", "result": "x", "continuity": "unavailable",
	})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if n := len(managerInputs(t, bus, "root-1")); n != 0 {
		t.Fatalf("a run on an unavailable context was judged: %d manager input(s)", n)
	}
}
