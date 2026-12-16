// Tests for the addressed-reply lane (design D-i/D-j of channel-output-only):
// the conversationId schema (signals.go), its routing and validation
// (replysignal.go, HandleIngestSignalTask's branch in ingesttask.go), the
// GET /signal/threads lookup and the X-Agentops-Signal-Contract header
// (signals.go). Mirrors ingesttask_test.go's own helpers rather than
// reinventing them.
package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	ktypes "k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// queuedInputs reads what a reply/signal submitted onto name's own
// "in.conversation" queue key — the bus, never conv.Inputs, now that the
// append paths submit there instead (design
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
// "in.conversation" key, so a SECOND input behind it — otherwise blocked
// from Peek by entrylog's own blockedByKey rule, an earlier unsettled task
// of the same key hides every later one — becomes visible.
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

// ---- 3.1: the conversationId field's schema --------------------------------

// TestConversationIDNonStringValueRefused: `conversationId: 42` refuses the
// whole batch naming the field, before anything is enqueued.
func TestConversationIDNonStringValueRefused(t *testing.T) {
	source := sigTestSource("cid-nonstring-src", "ad")
	s, c := sigServer(t, source, chatChannelObj("cid-nonstring-chan", "tg"))
	rec := postSig(s, source.Name, []map[string]any{
		{"initiationId": "i-1", "kind": KindChat, "payload": "x",
			"labels": map[string]string{LabelChatChannel: "cid-nonstring-chan"}, "conversationId": 42},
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
		{"initiationId": "i-1", "kind": KindChat, "payload": "x",
			"labels": map[string]string{LabelChatChannel: "cid-empty-chan"}, "conversationId": ""},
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
		{"initiationId": "i-1", "kind": KindAlert, "payload": "x", "conversationId": "some-id"},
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
func mkReplyConv(t *testing.T, s *Server, c client.Client, spec replyConvSpec) state.ConversationRecord {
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
func replyPost(s *Server, spec replySpec) *httptest.ResponseRecorder {
	replySignalIDSeq++
	return postSig(s, spec.Source, []map[string]any{
		{"initiationId": spec.InitiationID, "conversationId": spec.ConversationID, "kind": KindChat, "payload": spec.Payload,
			"signalId": fmt.Sprintf("reply-%d", replySignalIDSeq), "labels": map[string]string{LabelChatChannel: spec.Channel}},
	})
}

// reloadConv re-reads a conversation by name straight from the store.
func reloadConv(t *testing.T, s *Server, name string) state.ConversationRecord {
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
	if len(sigs) != 1 || sigs[0].Status.Phase != agentopsv1alpha1.SignalDropped || sigs[0].Status.Reason != ReplyDropConversationUnknown {
		t.Fatalf("want one Signal Dropped/%s, got %+v", ReplyDropConversationUnknown, sigs)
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
	if len(sigs) != 1 || sigs[0].Status.Reason != ReplyDropCorrelationMismatch {
		t.Fatalf("want Dropped/%s, got %+v", ReplyDropCorrelationMismatch, sigs)
	}
	if got := len(listConvs(t, c)); got != before {
		t.Fatalf("a mismatched correlation id must open no conversation: before=%d after=%d", before, got)
	}
	if got := reloadConv(t, s, conv.Name); len(got.Inputs) != 0 {
		t.Fatalf("no input must be appended, got %+v", got.Inputs)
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
	if len(sigs) != 1 || sigs[0].Status.Reason != ReplyDropConversationClosed {
		t.Fatalf("want Dropped/%s, got %+v", ReplyDropConversationClosed, sigs)
	}
	if got := len(listConvs(t, c)); got != before {
		t.Fatalf("a closed-conversation reply must open no NEW conversation: before=%d after=%d", before, got)
	}
	got := reloadConv(t, s, conv.Name)
	if got.Phase != state.PhaseClosed {
		t.Fatalf("the addressed conversation must stay Closed, got %q", got.Phase)
	}
	if len(got.Inputs) != 0 {
		t.Fatalf("no input may be appended to a closed conversation, got %+v", got.Inputs)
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
	if len(sigs) != 1 || sigs[0].Status.Reason != ReplyDropChannelNotBound {
		t.Fatalf("want Dropped/%s, got %+v", ReplyDropChannelNotBound, sigs)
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
	if len(sigs) != 1 || sigs[0].Status.Reason != ReplyDropSelfInput {
		t.Fatalf("want Dropped/%s, got %+v", ReplyDropSelfInput, sigs)
	}
	if got := reloadConv(t, s, conv.Name); len(got.Inputs) != 0 {
		t.Fatalf("self-input must append nothing, got %+v", got.Inputs)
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

	if n := len(queuedInputs(t, s.Bus, conv.Name)); n != 1 {
		t.Fatalf("want the head of both quick replies queued, got %d", n)
	}
	drainHeadInput(t, s.Bus, conv.Name)
	if n := len(queuedInputs(t, s.Bus, conv.Name)); n != 1 {
		t.Fatalf("both quick replies must land, want one more behind the first, got %d", n)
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

	if op := findOpKind(s.Ops, "origin-type", chat.MsgRelay); op != nil {
		t.Fatalf("the origin channel must receive no relay of its own message, got %+v", op)
	}
	op := findOpKind(s.Ops, "other-type", chat.MsgRelay)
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
func findOpKind(q *chat.OpQueue, adapter string, kind chat.MessageKind) *chat.Op {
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
	if op.Message.Kind != chat.MsgNotice || !strings.Contains(op.Message.Body, "closed") || !strings.Contains(op.Message.Body, "Reopen") {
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

// ---- 3.6: GET /signal/threads ------------------------------------------------

func getThreads(s *Server, channel, threadID string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), "GET", "/signal/threads?channel="+channel+"&threadId="+threadID, http.NoBody)
	req.Header.Set("Authorization", "Bearer "+s.AdapterToken)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestSignalThreadsMissingParameterIsRefused(t *testing.T) {
	s, _ := sigServer(t)
	if rec := getThreads(s, "", "t1"); rec.Code != 400 {
		t.Fatalf("missing channel: %d %s", rec.Code, rec.Body.String())
	}
	if rec := getThreads(s, "some-chan", ""); rec.Code != 400 {
		t.Fatalf("missing threadId: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSignalThreadsUnknownChannelIs404(t *testing.T) {
	s, _ := sigServer(t)
	rec := getThreads(s, "no-such-channel", "t1")
	if rec.Code != 404 {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestSignalThreadsUnboundThreadIs404(t *testing.T) {
	ch := chatChannelObj("threads-unbound-chan", "tg")
	s, _ := sigServer(t, ch)
	rec := getThreads(s, ch.Name, "no-such-thread")
	if rec.Code != 404 {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestSignalThreadsConversationWithoutCorrelationIdIs409(t *testing.T) {
	ch := chatChannelObj("threads-409-chan", "tg")
	s, c := sigServer(t, ch)
	// CorrelationID deliberately left empty: a conversation that predates it.
	mkReplyConv(t, s, c, replyConvSpec{
		Name: "threads-409-conv", CorrelationID: "", Phase: state.PhaseIdle,
		Channels: []string{ch.Name}, Threads: map[string]string{ch.Name: "th-409"},
	})

	rec := getThreads(s, ch.Name, "th-409")
	if rec.Code != 409 {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestSignalThreadsResolvesIdsAndNothingElse(t *testing.T) {
	ch := chatChannelObj("threads-ok-chan", "tg")
	s, c := sigServer(t, ch)
	conv := mkReplyConv(t, s, c, replyConvSpec{
		Name: "threads-ok-conv", CorrelationID: "threads-ok-correlation", Phase: state.PhaseIdle,
		Channels: []string{ch.Name}, Threads: map[string]string{ch.Name: "th-ok"},
	})

	rec := getThreads(s, ch.Name, "th-ok")
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 2 {
		t.Fatalf("body must carry exactly conversationId and correlationId, got %+v", body)
	}
	if body["conversationId"] != conv.ID || body["correlationId"] != "threads-ok-correlation" {
		t.Fatalf("body = %+v, want conversationId=%q correlationId=%q", body, conv.ID, "threads-ok-correlation")
	}
}

// TestSignalThreadsRefusesADerivedChannelToken: signalAuth validates only
// against the SignalAdapter list, so a ChannelAdapter-derived token — valid
// on /channel/* — never opens this lookup.
func TestSignalThreadsRefusesADerivedChannelToken(t *testing.T) {
	adapter := &agentopsv1alpha1.ChannelAdapter{}
	adapter.Name, adapter.Namespace = "threads-401-adapter", sigTestNamespace
	ch := chatChannelObj("threads-401-chan", adapter.Name)
	s, _ := sigServer(t, ch, adapter)

	req := httptest.NewRequestWithContext(context.Background(), "GET", "/signal/threads?channel="+ch.Name+"&threadId=t1", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+chat.DeriveAdapterToken(s.AdapterToken, adapter.Name))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("a channel-adapter-derived token must be refused: %d %s", rec.Code, rec.Body.String())
	}
}

// ---- 3.7: X-Agentops-Signal-Contract on every /signal/* response -----------

func TestSignalContractHeaderOnSuccess(t *testing.T) {
	source := sigTestSource("contract-ok-src", "ad")
	s, _ := sigServer(t, source)
	rec := postSig(s, source.Name, []map[string]any{{"initiationId": "i-1", "payload": "x"}})
	if rec.Code != 202 {
		t.Fatalf("accept: %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Agentops-Signal-Contract"); got != SignalAdapterContractVersion {
		t.Fatalf("header = %q, want %q", got, SignalAdapterContractVersion)
	}
}

func TestSignalContractHeaderOnRefusal(t *testing.T) {
	s, _ := sigServer(t)
	rec := postSig(s, "any-source", []map[string]any{{"payload": "no initiationId"}})
	if rec.Code != 400 {
		t.Fatalf("want 400, got %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Agentops-Signal-Contract"); got != SignalAdapterContractVersion {
		t.Fatalf("header = %q, want %q even on a 400", got, SignalAdapterContractVersion)
	}
}

func TestSignalContractHeaderOnUnauthorized(t *testing.T) {
	s, _ := sigServer(t)
	req := httptest.NewRequestWithContext(context.Background(), "POST", "/signal/inbound", strings.NewReader(`{"source":"x","signals":[]}`))
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("want 401, got %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Agentops-Signal-Contract"); got != SignalAdapterContractVersion {
		t.Fatalf("header = %q, want %q even on a 401", got, SignalAdapterContractVersion)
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
	if queued := queuedInputs(t, s.Bus, conv.Name); len(queued) != 1 {
		t.Fatalf("want 1 ordinary reply input, got %d", len(queued))
	}
}
