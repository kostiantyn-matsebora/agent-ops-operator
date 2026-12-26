// Tests for the addressed-reply lane (design D-i/D-j of channel-output-only):
// the conversationId schema (signals.go), its routing and validation
// (replysignal.go, HandleIngestSignalTask's branch in ingesttask.go), the
// GET /signal/threads lookup and the X-Agentops-Signal-Contract header
// (signals.go). Mirrors ingesttask_test.go's own helpers rather than
// reinventing them.
package signals

import (
	conversationscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"

	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	ktypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// ---- 3.1: the conversationId field's schema --------------------------------

// TestConversationIDNonStringValueRefused: `conversationId: 42` refuses the
// whole batch naming the field, before anything is enqueued.
func TestConversationIDNonStringValueRefused(t *testing.T) {
	source := sigTestSource("cid-nonstring-src", "ad")
	s, c := sigServer(t, source, chatChannelObj("cid-nonstring-chan", "tg"))
	rec := postSig(s, source.Name, []map[string]any{
		{"initiationId": "i-1", "kind": domain.KindChat, "payload": "x",
			"labels": map[string]string{agentopsv1alpha1.LabelChatChannel: "cid-nonstring-chan"}, "conversationId": 42},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "conversationId") {
		t.Fatalf("status = %d body = %q, want 400 naming conversationId", rec.Code, rec.Body.String())
	}
	if n := len(listSignals(t, c)); n != 0 {
		t.Fatalf("a refused batch must store nothing, got %d Signals", n)
	}
}

// TestConversationIDEmptyStringRefused: an empty string is invalid too, not
// merely "unaddressed".
func TestConversationIDEmptyStringRefused(t *testing.T) {
	source := sigTestSource("cid-empty-src", "ad")
	s, _ := sigServer(t, source, chatChannelObj("cid-empty-chan", "tg"))
	rec := postSig(s, source.Name, []map[string]any{
		{"initiationId": "i-1", "kind": domain.KindChat, "payload": "x",
			"labels": map[string]string{agentopsv1alpha1.LabelChatChannel: "cid-empty-chan"}, "conversationId": ""},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "conversationId") {
		t.Fatalf("status = %d body = %q, want 400 naming conversationId", rec.Code, rec.Body.String())
	}
}

// TestConversationIDOnNonChatKindRefused: the field is accepted on a chat
// signal only — any other kind refuses it, even with a syntactically valid
// string.
func TestConversationIDOnNonChatKindRefused(t *testing.T) {
	source := sigTestSource("cid-kind-src", "ad")
	s, _ := sigServer(t, source)
	rec := postSig(s, source.Name, []map[string]any{
		{"initiationId": "i-1", "kind": domain.KindAlert, "payload": "x", "conversationId": "some-id"},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "conversationId") {
		t.Fatalf("status = %d body = %q, want 400 naming conversationId", rec.Code, rec.Body.String())
	}
}

// TestConversationIDNullIsUnaddressed: JSON null is accepted and routes
// exactly as an absent field — stored as an ordinary (unaddressed) Signal.
func TestConversationIDNullIsUnaddressed(t *testing.T) {
	source := sigTestSource("cid-null-src", "ad")
	s, c := sigServer(t, source)
	rec := postSig(s, source.Name, []map[string]any{
		{"initiationId": "i-1", "payload": "x", "conversationId": nil},
	})
	if rec.Code != 202 {
		t.Fatalf("null conversationId must be accepted: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))
	if n := len(listSignals(t, c)); n != 1 {
		t.Fatalf("want 1 Signal stored exactly as an unaddressed signal, got %d", n)
	}
}

// TestConversationIDAbsentRoutesAsToday: no field at all is the state every
// signal carried before this change — unaffected.
func TestConversationIDAbsentRoutesAsToday(t *testing.T) {
	source := sigTestSource("cid-absent-src", "ad")
	s, c := sigServer(t, source)
	rec := postSig(s, source.Name, []map[string]any{
		{"initiationId": "i-1", "payload": "x"},
	})
	if rec.Code != 202 {
		t.Fatalf("absent conversationId: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))
	if n := len(listSignals(t, c)); n != 1 {
		t.Fatalf("want 1 Signal, got %d", n)
	}
}

// ---- shared reply-lane fixtures ---------------------------------------------

// replyConvSpec is mkReplyConv's fixture, bundled to stay under the
// argument-limit linter (revive) without losing any of the per-case shape.
type replyConvSpec struct {
	Name          string
	CorrelationID string
	Phase         string
	Channels      []string
	Threads       map[string]string
}

// mkReplyConv creates a ConversationRecord through the store, bound to
// spec.Channels, with spec's correlationId and phase. The fake client mints
// no UID on Create (unlike a real apiserver — sigTestSource's own comment
// notes the same gap for a SignalSource's owner link), so this stamps one
// directly and re-reads through the store, which is what gives the returned
// record a non-empty, backend-shaped ID an addressed reply can target.
func mkReplyConv(t *testing.T, s *inbound, c client.Client, spec replyConvSpec) state.ConversationRecord {
	t.Helper()
	ctx := context.Background()
	tb := make([]state.ThreadBinding, 0, len(spec.Threads))
	for ch, tid := range spec.Threads {
		tb = append(tb, state.ThreadBinding{Channel: ch, ThreadID: tid})
	}
	if _, _, err := s.Conversations.Create(ctx, state.Key(spec.Name), state.ConversationRecord{
		Name: spec.Name, CorrelationID: spec.CorrelationID, Phase: spec.Phase,
		ChannelRefs: spec.Channels, Threads: tb,
	}); err != nil {
		t.Fatalf("create fixture conversation %q: %v", spec.Name, err)
	}
	var conv agentopsv1alpha1.Conversation
	if err := c.Get(ctx, client.ObjectKey{Namespace: sigTestNamespace, Name: spec.Name}, &conv); err != nil {
		t.Fatalf("read back fixture conversation %q: %v", spec.Name, err)
	}
	conv.UID = ktypes.UID("uid-" + spec.Name)
	if err := c.Update(ctx, &conv); err != nil {
		t.Fatalf("stamp a UID on fixture conversation %q: %v", spec.Name, err)
	}
	rec, _, err := s.Conversations.Get(ctx, state.Key(spec.Name))
	if err != nil {
		t.Fatalf("reload fixture conversation %q: %v", spec.Name, err)
	}
	return rec
}

// replySignalIDSeq gives every replyPost call its own signalId — the text
// under test is a person's own words and may carry spaces the signalId
// vocabulary forbids, so it is never derived from the payload.
var replySignalIDSeq int

// replySpec is replyPost's own argument bundle, same reason as replyConvSpec.
type replySpec struct {
	Source         string
	ConversationID string
	InitiationID   string
	Channel        string
	Payload        string
}

// replyPost posts one addressed chat signal reply.
func replyPost(s *inbound, spec replySpec) *httptest.ResponseRecorder {
	replySignalIDSeq++
	return postSig(s, spec.Source, []map[string]any{
		{"initiationId": spec.InitiationID, "conversationId": spec.ConversationID, "kind": domain.KindChat, "payload": spec.Payload,
			"signalId": fmt.Sprintf("reply-%d", replySignalIDSeq), "labels": map[string]string{agentopsv1alpha1.LabelChatChannel: spec.Channel}},
	})
}

// reloadConv re-reads a conversation by name straight from the store.
// queuedInputs lists the inputs waiting on a conversation's input queue, and
// fails when its record carries one (nothing queues on the record any more).
func queuedInputs(t *testing.T, s *inbound, name string) []state.InputItem {
	t.Helper()
	if rec := reloadConv(t, s, name); rec.HasLegacyInputs() {
		t.Fatalf("%s: the record must carry no input entry, got %+v", name, rec.LegacyPendingInputs())
	}
	waiting, err := s.Inputs.Waiting(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	items := make([]state.InputItem, 0, len(waiting))
	for i := range waiting {
		items = append(items, waiting[i].Item)
	}
	return items
}

func reloadConv(t *testing.T, s *inbound, name string) state.ConversationRecord {
	t.Helper()
	rec, _, err := s.Conversations.Get(context.Background(), state.Key(name))
	if err != nil {
		t.Fatalf("reload conversation %q: %v", name, err)
	}
	return rec
}

// ---- 3.2: the four-step validation table, one test per reason --------------

func TestResolveReplyDropsConversationUnknown(t *testing.T) {
	source := sigTestSource("reply-unknown-src", "ad")
	s, c := sigServer(t, source, chatChannelObj("reply-unknown-chan", "tg"))
	before := len(listConvs(t, c))

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: "no-such-conversation-id", InitiationID: "init-1", Channel: "reply-unknown-chan", Payload: "hello"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	sigs := listSignals(t, c)
	if len(sigs) != 1 || sigs[0].Status.Phase != agentopsv1alpha1.SignalDropped || sigs[0].Status.Reason != conversationscontract.ReplyDropConversationUnknown {
		t.Fatalf("want one Signal Dropped/%s, got %+v", conversationscontract.ReplyDropConversationUnknown, sigs)
	}
	if got := len(listConvs(t, c)); got != before {
		t.Fatalf("an unknown id must open no conversation: before=%d after=%d", before, got)
	}
}

func TestResolveReplyDropsCorrelationMismatch(t *testing.T) {
	source := sigTestSource("reply-mismatch-src", "ad")
	s, c := sigServer(t, source, chatChannelObj("reply-mismatch-chan", "tg"))
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-mismatch-conv", CorrelationID: "the-real-correlation", Phase: state.PhaseIdle,
		Channels: []string{"reply-mismatch-chan"}, Threads: map[string]string{"reply-mismatch-chan": "t1"},
	})
	before := len(listConvs(t, c))

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "a-different-initiationid", Channel: "reply-mismatch-chan", Payload: "hello"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	sigs := listSignals(t, c)
	if len(sigs) != 1 || sigs[0].Status.Reason != conversationscontract.ReplyDropCorrelationMismatch {
		t.Fatalf("want Dropped/%s, got %+v", conversationscontract.ReplyDropCorrelationMismatch, sigs)
	}
	if got := len(listConvs(t, c)); got != before {
		t.Fatalf("a mismatched correlation id must open no conversation: before=%d after=%d", before, got)
	}
	if got := queuedInputs(t, s, conv.Name); len(got) != 0 {
		t.Fatalf("no input must be appended, got %+v", got)
	}
}

func TestResolveReplyDropsConversationClosed(t *testing.T) {
	source := sigTestSource("reply-closed-src", "ad")
	s, c := sigServer(t, source, chatChannelObj("reply-closed-chan", "tg"))
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-closed-conv", CorrelationID: "closed-correlation", Phase: state.PhaseClosed,
		Channels: []string{"reply-closed-chan"}, Threads: map[string]string{"reply-closed-chan": "t1"},
	})
	before := len(listConvs(t, c))

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "closed-correlation", Channel: "reply-closed-chan", Payload: "still there?"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	sigs := listSignals(t, c)
	if len(sigs) != 1 || sigs[0].Status.Reason != conversationscontract.ReplyDropConversationClosed {
		t.Fatalf("want Dropped/%s, got %+v", conversationscontract.ReplyDropConversationClosed, sigs)
	}
	if got := len(listConvs(t, c)); got != before {
		t.Fatalf("a closed-conversation reply must open no NEW conversation: before=%d after=%d", before, got)
	}
	got := reloadConv(t, s, conv.Name)
	if got.Phase != state.PhaseClosed {
		t.Fatalf("the addressed conversation must stay Closed, got %q", got.Phase)
	}
	if queued := queuedInputs(t, s, conv.Name); len(queued) != 0 {
		t.Fatalf("no input may be appended to a closed conversation, got %+v", queued)
	}
}

func TestResolveReplyDropsChannelNotBound(t *testing.T) {
	source := sigTestSource("reply-notbound-src", "ad")
	s, c := sigServer(t, source, chatChannelObj("reply-notbound-chan", "tg"), chatChannelObj("reply-notbound-other", "tg"))
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-notbound-conv", CorrelationID: "notbound-correlation", Phase: state.PhaseIdle,
		Channels: []string{"reply-notbound-chan"}, Threads: map[string]string{"reply-notbound-chan": "t1"},
	})
	before := len(listConvs(t, c))

	// the label names a channel the conversation holds NO binding on
	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "notbound-correlation", Channel: "reply-notbound-other", Payload: "hello"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	sigs := listSignals(t, c)
	if len(sigs) != 1 || sigs[0].Status.Reason != conversationscontract.ReplyDropChannelNotBound {
		t.Fatalf("want Dropped/%s, got %+v", conversationscontract.ReplyDropChannelNotBound, sigs)
	}
	if got := len(listConvs(t, c)); got != before {
		t.Fatalf("an unbound label must open no conversation: before=%d after=%d", before, got)
	}
}

// TestResolveReplyDropsSelfInput pins coordination-loop's guard on the reply
// lane: a reply whose origin channel label names the conversation itself
// (the shape a self-feeding loop takes) is dropped, never appended.
func TestResolveReplyDropsSelfInput(t *testing.T) {
	source := sigTestSource("reply-self-src", "ad")
	s, c := sigServer(t, source)
	// Bound to nothing real: the self-input check fires before any bound-
	// channel check is reached (router.go/resolveReply ordering).
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-self-conv", CorrelationID: "self-correlation", Phase: state.PhaseIdle,
		Channels: nil, Threads: nil,
	})

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "self-correlation", Channel: conv.Name, Payload: "echo of myself"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	sigs := listSignals(t, c)
	if len(sigs) != 1 || sigs[0].Status.Reason != conversationscontract.ReplyDropSelfInput {
		t.Fatalf("want Dropped/%s, got %+v", conversationscontract.ReplyDropSelfInput, sigs)
	}
	if got := queuedInputs(t, s, conv.Name); len(got) != 0 {
		t.Fatalf("self-input must append nothing, got %+v", got)
	}
}

// listConvs lists every state.ConversationRecord — used to prove a drop opens
// NO conversation, new or otherwise.
func listConvs(t *testing.T, c client.Client) []agentopsv1alpha1.Conversation {
	t.Helper()
	var list agentopsv1alpha1.ConversationList
	if err := c.List(context.Background(), &list, client.InNamespace(sigTestNamespace)); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

// ---- 3.3: a reply is exempt from cooldown ------------------------------------

// TestAddressedReplyIsExemptFromCooldown: handleReplySignal never touches
// signalroute/the cooldown book at all — this pins that two quick addressed
// replies both land on a source whose would-be cooldown is nonzero,
// regardless of CooldownHours, since that field is never even read on this
// lane. The CONTRASTING half (an unaddressed origination still cooling down)
// is signalroute's own existing, unmodified behavior and is pinned where
// SignalReconciler actually runs (internal/integration).
func TestAddressedReplyIsExemptFromCooldown(t *testing.T) {
	source := sigTestSource("reply-cooldown-src", "ad")
	source.Spec.CooldownHours = 6
	s, c := sigServer(t, source, chatChannelObj("reply-cooldown-chan", "tg"))
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-cooldown-conv", CorrelationID: "cooldown-correlation", Phase: state.PhaseIdle,
		Channels: []string{"reply-cooldown-chan"}, Threads: map[string]string{"reply-cooldown-chan": "t1"},
	})

	for i, text := range []string{"first reply", "second reply"} {
		rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "cooldown-correlation", Channel: "reply-cooldown-chan", Payload: text})
		if rec.Code != 202 {
			t.Fatalf("reply %d accept: %d %s", i, rec.Code, rec.Body.String())
		}
		drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))
	}

	if queued := queuedInputs(t, s, conv.Name); len(queued) != 2 {
		t.Fatalf("both quick replies must land, want 2 inputs, got %d: %+v", len(queued), queued)
	}
	sigs := listSignals(t, c)
	if len(sigs) != 2 {
		t.Fatalf("want 2 Signals recorded, got %d", len(sigs))
	}
	for _, sg := range sigs {
		if sg.Status.Phase != agentopsv1alpha1.SignalRouted {
			t.Fatalf("a landed reply must record Routed, got %+v", sg.Status)
		}
	}
}

// TestAddressedReplyDrawsTheSourceToConversationHop: a reply bypasses the
// claim, so no signal.claimed ever lights the signal source. It must emit
// signal.replied, source -> conversation, or a source carrying every reply
// reads as idle in the topology.
func TestAddressedReplyDrawsTheSourceToConversationHop(t *testing.T) {
	source := sigTestSource("reply-hop-src", "ad")
	s, c := sigServer(t, source, chatChannelObj("reply-hop-chan", "tg"))
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-hop-conv", CorrelationID: "hop-correlation", Phase: state.PhaseIdle,
		Channels: []string{"reply-hop-chan"}, Threads: map[string]string{"reply-hop-chan": "t1"},
	})
	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "hop-correlation", Channel: "reply-hop-chan", Payload: "hello"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	events, _ := s.Activity.Since("", 0)
	n := 0
	for _, e := range events {
		if e.Kind != activity.KindSignalReplied {
			continue
		}
		n++
		if e.From == nil || e.From.Kind != activity.NodeSignalSource || e.From.Name != source.Name ||
			e.To == nil || e.To.Kind != activity.NodeConversation || e.To.Name != conv.Name {
			t.Fatalf("signal.replied must run source -> conversation, got %+v -> %+v", e.From, e.To)
		}
	}
	if n != 1 {
		t.Fatalf("want exactly one signal.replied, got %d", n)
	}
}

// ---- 3.4: echo exclusion by the agentops.dev/channel label -------------------

// TestAddressedReplyExcludesOriginButReachesOtherBoundChannels: a reply
// labelled one bound channel is delivered to every OTHER bound channel as a
// relay, and never back to the channel it named (chat-signal-origination,
// signal-adapter-contract).
func TestAddressedReplyExcludesOriginButReachesOtherBoundChannels(t *testing.T) {
	source := sigTestSource("reply-echo-src", "ad")
	origin := chatChannelObj("reply-echo-origin", "origin-type")
	other := chatChannelObj("reply-echo-other", "other-type")
	s, c := sigServer(t, source, origin, other)
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-echo-conv", CorrelationID: "echo-correlation", Phase: state.PhaseIdle,
		Channels: []string{origin.Name, other.Name}, Threads: map[string]string{origin.Name: "t-origin", other.Name: "t-other"},
	})

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "echo-correlation", Channel: origin.Name, Payload: "does anyone see this twice?"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	if op := findOpKind(s.Ops, "origin-type", channelsdomain.MsgRelay); op != nil {
		t.Fatalf("the origin channel must receive no relay of its own message, got %+v", op)
	}
	op := findOpKind(s.Ops, "other-type", channelsdomain.MsgRelay)
	if op == nil {
		t.Fatal("the other bound channel must receive the reply as a relay")
	}
	if op.Message.Origin != origin.Name || op.Message.Body != "does anyone see this twice?" {
		t.Fatalf("relay must carry the origin and the text verbatim: %+v", op.Message)
	}
}

// findOpKind drains every op the queue currently holds for adapter, looking
// for one of kind — every op it reads is acknowledged, same as claimOp,
// since a test reading past the one it wants must not leave it stranded for
// a later Read in the same test to see twice.
func findOpKind(q *channelshandler.OpQueue, adapter string, kind channelsdomain.MessageKind) *channelshandler.Op {
	ctx := context.Background()
	for _, op := range q.Read(ctx, adapter, 10) {
		if _, err := q.Acknowledge(ctx, adapter, op.ID); err != nil {
			continue
		}
		if op.Message != nil && op.Message.Kind == kind {
			return op
		}
	}
	return nil
}

// ---- 3.5: a reply to a Closed conversation posts the visible notice --------

// TestReplyToClosedConversationPostsNoticeAndStaysClosed: FanOutThread is not
// involved — a dropped reply appends no input to fan out — but the SAME
// notice-posting mechanism (Ops.EnqueueMessage) that every other manager-
// authored notice uses reaches the labelled surface's own queue.
func TestReplyToClosedConversationPostsNoticeAndStaysClosed(t *testing.T) {
	source := sigTestSource("reply-noticeclosed-src", "ad")
	ch := chatChannelObj("reply-noticeclosed-chan", "noticeclosed-type")
	s, c := sigServer(t, source, ch)
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-noticeclosed-conv", CorrelationID: "notice-correlation", Phase: state.PhaseClosed,
		Channels: []string{ch.Name}, Threads: map[string]string{ch.Name: "t1"},
	})

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "notice-correlation", Channel: ch.Name, Payload: "still there?"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	op := claimOp(s.Ops, "noticeclosed-type")
	if op == nil || op.Message == nil {
		t.Fatal("the labelled surface must be told")
	}
	if op.Message.Kind != channelsdomain.MsgNotice || !strings.Contains(op.Message.Body, "closed") || !strings.Contains(op.Message.Body, "Reopen") {
		t.Fatalf("notice must name the conversation closed and name reopen, got %+v", op.Message)
	}
	if op.ThreadID == nil || *op.ThreadID != "t1" {
		t.Fatalf("notice must land on the conversation's OWN bound thread, got %v", op.ThreadID)
	}

	got := reloadConv(t, s, conv.Name)
	if got.Phase != state.PhaseClosed {
		t.Fatalf("must stay Closed, got %q", got.Phase)
	}
}

// ---- 3.8: a typed /close or /exit arriving as an addressed reply ----------

// TestAddressedReplyInterpretsClose: the manager, not the surface, decides
// what the text means — a reply reading "/close" ends the conversation
// exactly as the channel-inbound lane's own isCloseCommand does, and stores
// no Signal for it (mirrors answerCommands' in-place answers).
func TestAddressedReplyInterpretsClose(t *testing.T) {
	source := sigTestSource("reply-close-src", "ad")
	ch := chatChannelObj("reply-close-chan", "tg")
	s, c := sigServer(t, source, ch)
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-close-conv", CorrelationID: "close-correlation", Phase: state.PhaseIdle,
		Channels: []string{ch.Name}, Threads: map[string]string{ch.Name: "t1"},
	})

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "close-correlation", Channel: ch.Name, Payload: "/close"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	got := reloadConv(t, s, conv.Name)
	if got.Phase != state.PhaseClosed {
		t.Fatalf("a /close reply must close the conversation, got phase %q", got.Phase)
	}
	if n := len(listSignals(t, c)); n != 0 {
		t.Fatalf("an interpreted command stores no Signal, got %d", n)
	}
}

// TestAddressedReplyInterpretsExit: "/exit" is interpreted the same way —
// here with no runtime pod to release, which ReleaseRuntime answers with its
// own "nothing to release" notice rather than failing.
func TestAddressedReplyInterpretsExit(t *testing.T) {
	source := sigTestSource("reply-exit-src", "ad")
	ch := chatChannelObj("reply-exit-chan", "exit-type")
	s, c := sigServer(t, source, ch)
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-exit-conv", CorrelationID: "exit-correlation", Phase: state.PhaseIdle,
		Channels: []string{ch.Name}, Threads: map[string]string{ch.Name: "t1"},
	})

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "exit-correlation", Channel: ch.Name, Payload: "/exit"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	got := reloadConv(t, s, conv.Name)
	if got.Phase == state.PhaseClosed {
		t.Fatalf("/exit must not close the conversation")
	}
	if n := len(listSignals(t, c)); n != 0 {
		t.Fatalf("an interpreted command stores no Signal, got %d", n)
	}
	op := claimOp(s.Ops, "exit-type")
	if op == nil || op.Message == nil || !strings.Contains(op.Message.Body, "release") {
		t.Fatalf("/exit with no pod running must still answer, got %+v", op)
	}
}

// TestAddressedReplyWithTrailingTextIsNotACommand: "/close whenever you can"
// disqualifies, exactly as the channel-inbound lane's isCloseCommand already
// requires — an instruction for the agent, not a command for the manager.
func TestAddressedReplyWithTrailingTextIsNotACommand(t *testing.T) {
	source := sigTestSource("reply-notcmd-src", "ad")
	ch := chatChannelObj("reply-notcmd-chan", "tg")
	s, c := sigServer(t, source, ch)
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "reply-notcmd-conv", CorrelationID: "notcmd-correlation", Phase: state.PhaseIdle,
		Channels: []string{ch.Name}, Threads: map[string]string{ch.Name: "t1"},
	})

	rec := replyPost(s, replySpec{Source: source.Name, ConversationID: conv.ID, InitiationID: "notcmd-correlation", Channel: ch.Name, Payload: "/close the ticket once filed"})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	drainAllIngestTasks(t, s, len(acceptedIDs(t, rec)))

	got := reloadConv(t, s, conv.Name)
	if got.Phase == state.PhaseClosed {
		t.Fatal("trailing text must disqualify /close — this is an ordinary reply")
	}
	if queued := queuedInputs(t, s, conv.Name); len(queued) != 1 {
		t.Fatalf("want 1 ordinary reply input, got %d", len(queued))
	}
}
