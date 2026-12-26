package handler

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// handleReply is this package's own test stand-in for the retired
// HandleMessage (channel-output-only design D-f): every caller below used
// to post a bound-thread message through HandleMessage directly, which no
// longer exists now that a channel carries no inbound route of its own.
// It resolves the conversation exactly as HandleMessage did (convByThread's
// public wrapper), applies the same self-input/closed checks in the same
// order, then runs HandleAddressedReply — the live reply lane every
// production caller (httpapi's resolveReply) reaches the same way.
// errSelfInput guards the rule that a conversation must never receive its own
// output as an input (coordination-loop) — an inbound message whose origin
// channel is named identically to its own target conversation.
var errSelfInput = errors.New("refused: this input's origin is its own target conversation")

func handleReply(ctx context.Context, r *Router, ch *agentopsv1alpha1.Channel, threadID, text string) error {
	conv, err := r.ConversationByThread(ctx, ch, threadID)
	if err != nil {
		return err
	}
	if conv == nil {
		return nil // dropped by contract: no conversation bound to this thread
	}
	if ch.Name == conv.Name {
		return errSelfInput
	}
	if conv.Phase == state.PhaseClosed {
		r.Ops.EnqueueMessage(ctx, ch, conv, &threadID, ClosedConversationNotice())
		return nil
	}
	_, err = r.HandleAddressedReply(ctx, ch, conv, text, "")
	return err
}

// /close is the one command the REPLY path handles. Everything else a person
// types in a thread is the agent's business, so the tests here are mostly about
// what /close must NOT do: reach the agent, leave the conversation open, or
// close only the channel it arrived on.

const testNS = "agent-ops"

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
// when it carries none — the fake client, unlike a real apiserver, never
// mints one for an object seeded through WithObjects. conversation-identity
// moved CausedBy.Parent to the parent's ID, and most fixtures in this
// package still write it as the parent's Name — the trivial, legitimate
// case the design permits, where a test does not care whether the two
// differ. A test that DOES care sets a distinct UID itself, which this never
// overrides.
func assignUIDs(objs []client.Object) {
	for _, o := range objs {
		if o.GetUID() == "" {
			o.SetUID(types.UID(o.GetName()))
		}
	}
}

// closeFixture builds a conversation bound to two channels, each with a thread.
func closeFixture(t *testing.T, objs ...client.Object) (*Router, *channelshandler.OpQueue, client.Client) {
	t.Helper()
	assignUIDs(objs)
	// WithStatusSubresource: closing is a STATUS write now, and the fake client
	// silently drops status patches for types it does not know have the
	// subresource — which would make every assertion here pass for the wrong
	// reason.
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(objs...).Build()
	// async-command-bus task 6: OpQueue is bus-backed now, even in a test
	// that never touches the bus directly — a fresh, unshared memory bus per
	// fixture, exactly like every other OpQueue test in this package.
	q := &channelshandler.OpQueue{Conversations: newTestStore(c), Runs: newTestRuns(c), Registry: channelshandler.NewRegistry(), Transport: testBus()}
	p := peersOver(t, peerWorld{c: c, ns: testNS, q: q, store: newTestStore(c), runs: newTestRuns(c), rt: runtimes.Config{}})
	return &Router{Client: c, Reader: c, Conversations: newTestStore(c), Runs: newTestRuns(c), Blobs: newTestBlobs(c), Inputs: newTestInputs(c), Namespaces: kernel.Namespaces{Control: testNS, Conversations: testNS}, Ops: NewOutbox(p), Peers: p}, q, c
}

func nsChannel(name, adapter string) *agentopsv1alpha1.Channel {
	ch := testChannel(name, adapter)
	ch.Namespace = testNS
	return ch
}

func boundConv(name string, channels ...string) *agentopsv1alpha1.Conversation {
	c := &agentopsv1alpha1.Conversation{}
	c.Name, c.Namespace = name, testNS
	for _, ch := range channels {
		c.Spec.ChannelRefs = append(c.Spec.ChannelRefs, agentopsv1alpha1.ObjectRef{Name: ch})
		c.Status.Threads = append(c.Status.Threads, agentopsv1alpha1.ThreadBinding{
			Channel: ch, ThreadID: "thread-" + ch,
		})
	}
	return c
}

func drain(q *channelshandler.OpQueue, adapter string) []*channelshandler.Op {
	var out []*channelshandler.Op
	for {
		op := claim(q, adapter)
		if op == nil {
			return out
		}
		out = append(out, op)
	}
}

// drainCompleting is drain, but Completes each op (an empty, successful
// OpResult) before claiming the next — a well-behaved adapter's own loop,
// needed by a test that enqueues more than one op sharing a Key
// (conversation × channel): design D-2 serializes those strictly, so the
// second is not claimable until the first settles. Plain drain stays the
// default because several tests depend on the opposite — observing state
// AFTER a claim but BEFORE any completion (e.g. an undelivered-reply note
// that must survive re-derivation, not just re-queueing).
func drainCompleting(q *channelshandler.OpQueue, adapter string) []*channelshandler.Op {
	var out []*channelshandler.Op
	for {
		op := claim(q, adapter)
		if op == nil {
			return out
		}
		out = append(out, op)
		q.Complete(context.Background(), op.ID, channelsdomain.OpResult{})
	}
}

// Closing is a state transition now, not a deletion: the object survives at
// phase Closed with its runs, its context handle and its volume state intact,
// which is what makes it reopenable. Deletion is a second verb with its own
// flag and its own clock.
func TestCloseInThreadClosesAndSaysGoodbyeOnEveryChannel(t *testing.T) {
	conv := boundConv("conv-1", "c1", "c2")
	r, q, c := closeFixture(t, nsChannel("c1", "slack"), nsChannel("c2", "teams"), conv)

	thread := "thread-c1"
	if err := handleReply(context.Background(), r, nsChannel("c1", "slack"), thread, "/close"); err != nil {
		t.Fatal(err)
	}

	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "conv-1"}, &got); err != nil {
		t.Fatalf("closing must NOT delete the conversation: %v", err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("phase must be Closed, got %q", got.Status.Phase)
	}
	if got.Status.ClosedAt == nil {
		t.Fatal("closedAt must be stamped — it is the origin of the delete clock")
	}

	// the farewell reaches BOTH bound threads — closing ends the conversation,
	// not the surface the command arrived on
	for _, tc := range []struct{ adapter, thread string }{{"slack", "thread-c1"}, {"teams", "thread-c2"}} {
		ops := drain(q, tc.adapter)
		if len(ops) != 1 {
			t.Fatalf("%s: want one farewell op, got %d", tc.adapter, len(ops))
		}
		if ops[0].Kind != channelsdomain.OpSend || ops[0].ThreadID == nil || *ops[0].ThreadID != tc.thread {
			t.Fatalf("%s: farewell op %+v", tc.adapter, ops[0])
		}
		if !strings.Contains(opBody(ops[0]), "closed") {
			t.Fatalf("%s: farewell text %q", tc.adapter, opBody(ops[0]))
		}
	}
}

// Closing now cascades to every live descendant too — the same
// cascadeCloseMembers helper the coordinator's own MCP close verb already
// uses (coordinate.go), so a human's /close reaches a root's members and
// their own members, recursively, exactly as that verb does. No reason is
// required or threaded through for a plain human close.
func TestCloseInThreadCascadesToMembersTwoLevelsDeep(t *testing.T) {
	root := boundConv("root-1", "c1")
	member := &agentopsv1alpha1.Conversation{}
	member.Name, member.Namespace = "member-1", testNS
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: root.Name, Entry: "worker"}
	member.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: root.Name}
	grandchild := &agentopsv1alpha1.Conversation{}
	grandchild.Name, grandchild.Namespace = "grandchild-1", testNS
	grandchild.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: member.Name, Entry: "helper"}
	grandchild.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: member.Name}

	r, _, c := closeFixture(t, nsChannel("c1", "slack"), root, member, grandchild)

	thread := "thread-c1"
	if err := handleReply(context.Background(), r, nsChannel("c1", "slack"), thread, "/close"); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"root-1", "member-1", "grandchild-1"} {
		var got agentopsv1alpha1.Conversation
		if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: name}, &got); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
			t.Fatalf("%s must close with its root, got phase %q", name, got.Status.Phase)
		}
		if got.Status.CloseReason != "" {
			t.Fatalf("%s: a plain human close must carry no reason, got %q", name, got.Status.CloseReason)
		}
	}
}

// A plain conversation with no members closes exactly as before — the
// cascade finds nothing labelled as its member and changes nothing else.
func TestCloseInThreadWithNoMembersIsUnaffected(t *testing.T) {
	conv := boundConv("conv-1", "c1")
	r, _, c := closeFixture(t, nsChannel("c1", "slack"), conv)

	thread := "thread-c1"
	if err := handleReply(context.Background(), r, nsChannel("c1", "slack"), thread, "/close"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "conv-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("phase must be Closed, got %q", got.Status.Phase)
	}
}

func TestCloseIsNotHandedToTheAgent(t *testing.T) {
	conv := boundConv("conv-1", "c1")
	// nothing may be appended even though the reply path is what saw the text
	r, _, c := closeFixture(t, nsChannel("c1", "slack"), conv)

	thread := "thread-c1"
	if err := handleReply(context.Background(), r, nsChannel("c1", "slack"), thread, "/close@AgentOpsBot"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "conv-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("bot-suffixed /close must close too, got phase %q", got.Status.Phase)
	}
	if len(got.Spec.Inputs) != 0 {
		t.Fatalf("the command must not become an input: %+v", got.Spec.Inputs)
	}
}

func TestCloseNamesAbandonedWork(t *testing.T) {
	conv := boundConv("conv-1", "c1")
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "run-7"}
	r, q, _ := closeFixture(t, nsChannel("c1", "slack"), conv)

	thread := "thread-c1"
	if err := handleReply(context.Background(), r, nsChannel("c1", "slack"), thread, "/close"); err != nil {
		t.Fatal(err)
	}
	ops := drain(q, "slack")
	if len(ops) != 1 || !strings.Contains(opBody(ops[0]), "run-7") {
		t.Fatalf("farewell must name the abandoned run: %+v", ops)
	}
}

func TestOrdinaryReplyStillReachesTheAgent(t *testing.T) {
	conv := boundConv("conv-1", "c1")
	r, _, c := closeFixture(t, nsChannel("c1", "slack"), conv)

	thread := "thread-c1"
	// trailing text makes it an instruction, not the command
	if err := handleReply(context.Background(), r, nsChannel("c1", "slack"), thread, "/close the incident once you have filed it"); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: testNS, Name: "conv-1"}, &got); err != nil {
		t.Fatalf("conversation must survive: %v", err)
	}
	if waiting := waitingOf(t, r, "conv-1"); len(waiting) != 1 || waiting[0].Item.Type != state.InputReply {
		t.Fatalf("reply input: %+v", waiting)
	}
}

func TestCloseOnGeneralSurfaceAnswersWithUsage(t *testing.T) {
	r, q, c := closeFixture(t, nsChannel("c1", "slack"))
	cmd, ok := parseAddr("/close")
	if !ok {
		t.Fatal("parse")
	}
	if err := r.HandleCommand(context.Background(), nsChannel("c1", "slack"), cmd, Speaker{}); err != nil {
		t.Fatal(err)
	}
	ops := drain(q, "slack")
	if len(ops) != 1 || ops[0].ThreadID != nil {
		t.Fatalf("want one general-surface reply, got %+v", ops)
	}
	if !strings.Contains(opBody(ops[0]), "/close") || strings.Contains(opBody(ops[0]), "Unknown agent") {
		t.Fatalf("must explain usage rather than report an unknown pipeline: %q", opBody(ops[0]))
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("general-surface /close created %d conversation(s)", len(list.Items))
	}
}

func TestIsCloseCommand(t *testing.T) {
	for text, want := range map[string]bool{
		"/close":              true,
		"/close@AgentOpsBot":  true,
		"/close ":             true,
		"/closer":             false,
		"/close:agent":        false,
		"/close file the doc": false,
		"close":               false,
		"please /close":       false,
	} {
		if got := bareRouter(t).isCloseCommand(context.Background(), strings.TrimSpace(text)); got != want {
			t.Errorf("isCloseCommand(%q) = %v, want %v", text, got, want)
		}
	}
}

// opBody is the message body an op would render from, or "" when the op carries
// no message. Tests assert on MEANING now — the markup is the adapter's.
func opBody(op *channelshandler.Op) string {
	if op == nil || op.Message == nil {
		return ""
	}
	return op.Message.Body
}

// A reopen is announced by the MANAGER on every bound thread — not synthesized
// by whichever adapter happens to implement it, which would leave the other
// surfaces silently starting to work again.
func TestReopenNoticeReachesEveryBoundThread(t *testing.T) {
	conv := boundConv("conv-1", "c1", "c2")
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	conv.Status.Reopens = 1
	r, q, _ := closeFixture(t, nsChannel("c1", "slack"), nsChannel("c2", "teams"), conv)

	r.FanOutThread(context.Background(), crRec(conv))

	// drainCompleting: each reopen notice shares its own conversation×
	// channel Key with whatever the SAME reopen count re-derives later in
	// this test (design D-2) — completing here is what lets that later
	// re-derive be claimable at all, and does not weaken the dedup check
	// below (a Succeeded task still suppresses a fresh Submit within its
	// window, design D-4).
	for _, tc := range []struct{ adapter, thread string }{{"slack", "thread-c1"}, {"teams", "thread-c2"}} {
		ops := drainCompleting(q, tc.adapter)
		if len(ops) != 1 {
			t.Fatalf("%s: want one reopen notice, got %d", tc.adapter, len(ops))
		}
		if ops[0].ThreadID == nil || *ops[0].ThreadID != tc.thread {
			t.Fatalf("%s: notice went to %v", tc.adapter, ops[0].ThreadID)
		}
		if !strings.Contains(opBody(ops[0]), "reopened") {
			t.Fatalf("%s: notice text %q", tc.adapter, opBody(ops[0]))
		}
	}

	// Re-derived on every reconcile, so it must dedup — and a SECOND reopen
	// must get its own.
	r.FanOutThread(context.Background(), crRec(conv))
	if again := drain(q, "slack"); len(again) != 0 {
		t.Fatalf("a re-derived notice must dedup: %d", len(again))
	}
	conv.Status.Reopens = 2
	// The fan-out reads the conversation by name, through the channels
	// module, so the second reopen is made on the stored object too.
	var stored agentopsv1alpha1.Conversation
	if err := r.Client.Get(context.Background(), client.ObjectKeyFromObject(conv), &stored); err != nil {
		t.Fatal(err)
	}
	stored.Status.Reopens = 2
	if err := r.Client.Status().Update(context.Background(), &stored); err != nil {
		t.Fatal(err)
	}
	r.FanOutThread(context.Background(), crRec(conv))
	if second := drainCompleting(q, "slack"); len(second) != 1 {
		t.Fatalf("a second reopen is owed its own notice, got %d", len(second))
	}
}

// ---- the Pipeline listing -----------------------------------------------
//
// The listing lists PIPELINES and is now named for them. `/agents` was wrong
// twice: "agent" already names a definition inside a profile's repository, and
// the listing has never held one. It keeps WORKING — it is published in installs
// already — but nothing offers, registers or prints it.

func listingBody(t *testing.T, r *Router, q *channelshandler.OpQueue, text string) string {
	t.Helper()
	cmd, ok := parseAddr(text)
	if !ok {
		t.Fatalf("parse %q", text)
	}
	if err := r.HandleCommand(context.Background(), nsChannel("c1", "slack"), cmd, Speaker{}); err != nil {
		t.Fatal(err)
	}
	// drainCompleting: a caller invoking this more than once against the
	// same q/r (TestListingAnswersBothNamesIdentically) shares one Key
	// (design D-2) across both calls, so the first reply must settle
	// before the second is claimable.
	ops := drainCompleting(q, "slack")
	if len(ops) != 1 {
		t.Fatalf("%q: want one reply, got %d", text, len(ops))
	}
	return opBody(ops[0])
}

func TestListingAnswersBothNamesIdentically(t *testing.T) {
	r, q, _ := closeFixture(t, pipeline("k8s-observe", "k8s-engineer", true))
	nu := listingBody(t, r, q, "/"+ListCommand)
	old := listingBody(t, r, q, "/"+RetiredListCommand)
	if nu != old {
		t.Fatalf("retired name answers differently:\n%s\n---\n%s", nu, old)
	}
	if !strings.Contains(nu, "k8s-observe") || !strings.Contains(nu, "k8s-engineer") {
		t.Fatalf("listing lacks the pipeline or its profile:\n%s", nu)
	}
}

// The reply is the most-read prose the manager emits. It must not call a
// Pipeline an agent, and must not advertise the retired second segment.
func TestListingSaysPipelineAndDropsTheRetiredForm(t *testing.T) {
	r, q, _ := closeFixture(t, pipeline("k8s-observe", "k8s-engineer", true))
	body := listingBody(t, r, q, "/"+ListCommand)
	for _, banned := range []string{"Agents", "<agent>", ":<role>", "/agents"} {
		if strings.Contains(body, banned) {
			t.Fatalf("listing still says %q:\n%s", banned, body)
		}
	}
	if !strings.Contains(body, "`/<pipeline> <task>`") {
		t.Fatalf("listing does not show the addressed form:\n%s", body)
	}
	// Both thread commands, together, with the difference stated — they are one
	// word apart and only one of them ends the conversation.
	for _, want := range []string{"/exit", "/close"} {
		if !strings.Contains(body, want) {
			t.Fatalf("listing omits %s:\n%s", want, body)
		}
	}
}

// Choices ride ALONGSIDE the prose: a transport with controls gets controls, one
// without still reads the list.
func TestListingOffersEachPipelineAsAChoice(t *testing.T) {
	r, q, _ := closeFixture(t,
		pipeline("k8s-observe", "k8s-engineer", true),
		pipeline("alert-investigator", "responder", true),
		pipeline("half-wired", "nobody", false),
	)
	cmd, _ := parseAddr("/" + ListCommand)
	if err := r.HandleCommand(context.Background(), nsChannel("c1", "slack"), cmd, Speaker{}); err != nil {
		t.Fatal(err)
	}
	ops := drain(q, "slack")
	got := map[string]string{}
	for _, c := range ops[0].Message.Choices {
		got[c.Label] = c.Command
	}
	if len(got) != 2 {
		t.Fatalf("want a choice per Ready pipeline, got %v", got)
	}
	if got["k8s-observe"] != "/k8s-observe" {
		t.Fatalf("choice command wrong: %v", got)
	}
	if _, ok := got["half-wired"]; ok {
		t.Fatal("unready pipeline offered as a choice")
	}
}

func TestUnknownPipelineRefusalNamesTheListingCommand(t *testing.T) {
	r, q, _ := closeFixture(t)
	body := listingBody(t, r, q, "/nope do a thing")
	if strings.Contains(body, "agent") {
		t.Fatalf("refusal calls a pipeline an agent: %q", body)
	}
	if !strings.Contains(body, "/"+ListCommand) {
		t.Fatalf("refusal does not point at the listing: %q", body)
	}
}

// Interception precedes the Pipeline lookup, which is what makes the commands
// reliable — so a Pipeline named after one is unreachable BY THAT COMMAND.
func TestPipelineNamedAfterACommandIsUnreachable(t *testing.T) {
	r, q, c := closeFixture(t, pipeline(ListCommand, "shadow", true))
	body := listingBody(t, r, q, "/"+ListCommand+" do a thing")
	if !strings.Contains(body, "Pipelines") {
		t.Fatalf("command was shadowed by a pipeline of the same name: %q", body)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("shadowing pipeline started %d conversation(s)", len(list.Items))
	}
	for _, name := range channelsdomain.ReservedCommands() {
		if name == "" {
			t.Fatal("reserved set holds an empty name")
		}
	}
}

// A Coordinator is addressable exactly as a Pipeline is (design D-B), and
// shares its choice list.
func TestListingOffersEachCoordinatorAsAChoiceToo(t *testing.T) {
	r, q, _ := closeFixture(t,
		pipeline("k8s-observe", "k8s-engineer", true),
		coordinator("incident-coordinator", "responder", true),
	)
	cmd, _ := parseAddr("/" + ListCommand)
	if err := r.HandleCommand(context.Background(), nsChannel("c1", "slack"), cmd, Speaker{}); err != nil {
		t.Fatal(err)
	}
	ops := drain(q, "slack")
	got := map[string]string{}
	for _, c := range ops[0].Message.Choices {
		got[c.Label] = c.Command
	}
	if len(got) != 2 || got["incident-coordinator"] != "/incident-coordinator" {
		t.Fatalf("want a choice for the Coordinator too, got %v", got)
	}
}

// Addressing a Coordinator opens a root bound to its OWN declared channels
// PLUS the origin surface (coordinator-unconditional-channels: a Coordinator
// now binds channels at creation exactly like a Pipeline), with its limits
// and escalation channels snapshotted (design D-B, D-E).
func TestAddressingACoordinatorBindsItsOwnChannelsPlusTheOriginSurface(t *testing.T) {
	co := coordinator("incident-coordinator", "responder", true)
	co.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "escalation-channel"}}
	co.Spec.Limits = &agentopsv1alpha1.CoordinatorLimits{MaxAgents: 4}
	r, _, c := closeFixture(t, co)
	cmd, _ := parseAddr("/incident-coordinator investigate api latency")
	if err := r.HandleCommand(context.Background(), nsChannel("c1", "slack"), cmd, Speaker{Sender: "someone"}); err != nil {
		t.Fatal(err)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(list.Items))
	}
	conv := list.Items[0]
	if conv.Spec.CoordinatorRef == nil || conv.Spec.CoordinatorRef.Name != "incident-coordinator" {
		t.Fatalf("coordinatorRef must name the addressed Coordinator: %+v", conv.Spec.CoordinatorRef)
	}
	if conv.Spec.PipelineRef != nil {
		t.Fatalf("only one of the two refs may be set: %+v", conv.Spec.PipelineRef)
	}
	gotChannels := map[string]bool{}
	for _, ref := range conv.Spec.ChannelRefs {
		gotChannels[ref.Name] = true
	}
	if len(gotChannels) != 2 || !gotChannels["escalation-channel"] || !gotChannels["c1"] {
		t.Fatalf("an addressed Coordinator conversation binds its OWN channels plus the origin surface: %+v",
			conv.Spec.ChannelRefs)
	}
	if len(conv.Spec.EscalationChannelRefs) != 1 || conv.Spec.EscalationChannelRefs[0].Name != "escalation-channel" {
		t.Fatalf("escalationChannelRefs must snapshot the Coordinator's own channelRefs: %+v",
			conv.Spec.EscalationChannelRefs)
	}
	if conv.Status.Budget == nil || conv.Status.Budget.MaxAgents != 4 {
		t.Fatalf("status.budget must snapshot the Coordinator's limits: %+v", conv.Status.Budget)
	}
}

// One Get per kind, Pipeline first (design D-B): a name held by both resolves
// to the Pipeline, and the collision is reported on the Coordinator's own
// Ready — never resolved here.
func TestPipelineResolvesBeforeCoordinatorOnASharedName(t *testing.T) {
	r, _, c := closeFixture(t,
		pipeline("shared-name", "pipe-profile", true),
		coordinator("shared-name", "co-profile", true),
	)
	cmd, _ := parseAddr("/shared-name do a thing")
	if err := r.HandleCommand(context.Background(), nsChannel("c1", "slack"), cmd, Speaker{}); err != nil {
		t.Fatal(err)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(list.Items))
	}
	conv := list.Items[0]
	if conv.Spec.PipelineRef == nil || conv.Spec.PipelineRef.Name != "shared-name" {
		t.Fatalf("Pipeline must resolve first on a shared name: %+v", conv.Spec)
	}
	if conv.Spec.CoordinatorRef != nil {
		t.Fatalf("only one of the two refs may be set: %+v", conv.Spec.CoordinatorRef)
	}
}

// Interception precedes the lookup for EITHER kind, exactly as it does for a
// Pipeline — so a Coordinator named after a manager command is unreachable by
// it too (chat-signal-origination).
func TestCoordinatorNamedAfterACommandIsUnreachable(t *testing.T) {
	r, q, c := closeFixture(t, coordinator(ListCommand, "shadow", true))
	body := listingBody(t, r, q, "/"+ListCommand+" do a thing")
	if !strings.Contains(body, "Pipelines") {
		t.Fatalf("command was shadowed by a coordinator of the same name: %q", body)
	}
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("shadowing coordinator started %d conversation(s)", len(list.Items))
	}
}

// Neither kind resolves → the refusal names both, never "agent".
func TestUnknownAddressRefusalNamesBothKinds(t *testing.T) {
	r, q, _ := closeFixture(t)
	body := listingBody(t, r, q, "/nope do a thing")
	if strings.Contains(body, "agent") {
		t.Fatalf("refusal calls a claimant an agent: %q", body)
	}
	if !strings.Contains(body, "pipeline") || !strings.Contains(body, "coordinator") {
		t.Fatalf("refusal must name both kinds: %q", body)
	}
}
