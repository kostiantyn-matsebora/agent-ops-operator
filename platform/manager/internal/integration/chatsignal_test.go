package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/httpapi"
)

// Origination is signal-only. These tests exercise the path a general-surface
// chat message actually takes: signal-telegram normalizes it and posts
// /signal/inbound, where the Pipeline CLAIMING the chat source decides who
// answers — no channel default, no creation-timestamp tiebreak.

var chatInitiationID int

// chatMessageHandle is the transport's own handle for the arriving message, as
// an adapter supplies it. OPAQUE to the manager, which stores and returns it
// unaltered — the tests assert exactly that and never its shape.
const chatMessageHandle = "tg-msg-4242"

// chatSignal posts one general-surface message as the chat adapter would.
func chatSignal(t *testing.T, srv *httpapi.Server, source, channel, text string) *httptest.ResponseRecorder {
	t.Helper()
	chatInitiationID++
	return adapterReq(srv, "POST", "/signal/inbound", map[string]any{
		"source": source,
		"signals": []map[string]any{{
			"initiationId": fmt.Sprintf("tg-%d", chatInitiationID),
			"kind":         "chat",
			"payload":      text,
			"labels": map[string]string{
				"agentops.dev/channel": channel,
				"agentops.dev/sender":  "somebody@example.com",
				"agentops.dev/message": chatMessageHandle,
			},
		}},
	}, "test-adapter-token")
}

// chatSignalWithReader posts one general-surface message carrying the
// originating surface's opaque reader key, exactly as the console and every
// other chat-signal adapter do — the field chatSignal above leaves empty for
// every other test, which do not care who typed it.
func chatSignalWithReader(t *testing.T, srv *httpapi.Server, source, channel, text, reader string) *httptest.ResponseRecorder {
	t.Helper()
	chatInitiationID++
	return adapterReq(srv, "POST", "/signal/inbound", map[string]any{
		"source": source,
		"signals": []map[string]any{{
			"initiationId": fmt.Sprintf("tg-%d", chatInitiationID),
			"kind":         "chat",
			"payload":      text,
			"reader":       reader,
			"labels": map[string]string{
				"agentops.dev/channel": channel,
				"agentops.dev/sender":  "somebody@example.com",
				"agentops.dev/message": chatMessageHandle,
			},
		}},
	}, "test-adapter-token")
}

// mkChatSource creates a chat SignalSource served by a telegram signal adapter.
func mkChatSource(t *testing.T, name, channel string) {
	t.Helper()
	src := &agentopsv1alpha1.SignalSource{}
	src.Name, src.Namespace = name, ns
	src.Spec.Adapter = "telegram"
	src.Spec.Config = &runtime.RawExtension{
		Raw: []byte(fmt.Sprintf(`{"chatId":"-100","channel":%q}`, channel)),
	}
	if err := k8sClient.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
}

var addressedReplySeq int

// addressedReplySpec is addressedReply/addressedReplyFrom's argument bundle,
// kept under the argument-limit linter (revive) without losing any field —
// Sender stays the one addressedReply's callers leave zero.
type addressedReplySpec struct {
	Source         string
	Channel        string
	CorrelationID  string
	ConversationID string
	Text           string
	Sender         string
}

// addressedReply posts one ADDRESSED reply (channel-output-only design D-i)
// against an already-open conversation — the replacement for the retired
// POST /channel/inbound's threaded-reply shape (design D-f), correlationId/
// conversationId taking over from threadId.
func addressedReply(t *testing.T, srv *httpapi.Server, spec addressedReplySpec) *httptest.ResponseRecorder {
	t.Helper()
	return addressedReplyFromCtx(context.Background(), t, srv, spec)
}

// addressedReplyFromCtx is addressedReply over a caller-supplied
// context — for the rare test helper that already holds one (contextcheck),
// rather than threading a context through every one of addressedReply's
// callers that has no use for one.
func addressedReplyFromCtx(ctx context.Context, t *testing.T, srv *httpapi.Server, spec addressedReplySpec) *httptest.ResponseRecorder {
	t.Helper()
	addressedReplySeq++
	labels := map[string]string{"agentops.dev/channel": spec.Channel}
	if spec.Sender != "" {
		labels["agentops.dev/sender"] = spec.Sender
	}
	return adapterReqCtx(ctx, srv, adapterHTTPReq{
		Method: "POST", Path: "/signal/inbound", Token: testMasterToken,
		Body: map[string]any{
			"source": spec.Source,
			"signals": []map[string]any{{
				"initiationId":   spec.CorrelationID,
				"conversationId": spec.ConversationID,
				"kind":           "chat",
				"payload":        spec.Text,
				"signalId":       fmt.Sprintf("reply-%d", addressedReplySeq),
				"labels":         labels,
			}},
		},
	})
}

// queuedConvInputs reads a conversation's own queued inputs through the bus
// (convinput.Waiting) and converts them to the CRD shape these tests
// already assert against, mirroring internal/httpapi/state.go's own
// inputItemWire — never conv.Spec.Inputs, which the one writer
// (chat.Router/internal/signalroute) no longer populates (design
// conversation-inputs-on-convoy-queues).
func queuedConvInputs(t *testing.T, srv *httpapi.Server, name string) []agentopsv1alpha1.InputItem {
	t.Helper()
	items, err := convinput.Waiting(context.Background(), srv.Bus, name)
	if err != nil {
		t.Fatalf("read queue of %s: %v", name, err)
	}
	out := make([]agentopsv1alpha1.InputItem, 0, len(items))
	for _, in := range items {
		item := agentopsv1alpha1.InputItem{
			ID: in.ID, Type: agentopsv1alpha1.InputType(in.Type), Payload: in.Payload, Agent: in.Agent,
		}
		if in.PayloadRef != "" {
			item.PayloadRef = &agentopsv1alpha1.ObjectRef{Name: string(in.PayloadRef)}
		}
		if !in.ReceivedAt.IsZero() {
			item.ReceivedAt = metav1.NewTime(in.ReceivedAt)
		}
		if in.Origin != nil {
			item.Origin = &agentopsv1alpha1.InputOrigin{
				Kind: agentopsv1alpha1.OriginKind(in.Origin.Kind), Name: in.Origin.Name,
				Entry: in.Origin.Entry, SignalKind: in.Origin.SignalKind, Sender: in.Origin.Sender,
			}
		}
		out = append(out, item)
	}
	return out
}

func convsBoundTo(t *testing.T, channel string) []agentopsv1alpha1.Conversation {
	t.Helper()
	var list agentopsv1alpha1.ConversationList
	if err := k8sClient.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	var out []agentopsv1alpha1.Conversation
	for i := range list.Items {
		if list.Items[i].BoundTo(channel) {
			out = append(out, list.Items[i])
		}
	}
	return out
}

// 7.1: a general-surface message opens a conversation with the CLAIMING
// pipeline's profile and channel set, and the source's counter moves.
func TestChatSignalOriginatesWithClaimingPipeline(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-chat")
	mkChannel(t, "chan-chat", "telegram")
	mkChatSource(t, "src-chat", "chan-chat")
	mkPipeline(t, "chat-pipe", []string{"src-chat"}, []string{"chan-chat"}, "prof-chat")
	reconcilePipeline(t, "chat-pipe")
	srv := apiServer()

	rec := chatSignal(t, srv, "src-chat", "chan-chat", "check the disk")
	if rec.Code != 202 {
		t.Fatalf("chat signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsBoundTo(t, "chan-chat")
	if len(convs) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(convs))
	}
	conv := convs[0]
	if conv.Spec.ProfileRef.Name != "prof-chat" {
		t.Fatalf("profile = %q, want the claiming pipeline's", conv.Spec.ProfileRef.Name)
	}
	queued := queuedConvInputs(t, srv, conv.Name)
	if len(queued) != 1 || queued[0].Type != agentopsv1alpha1.InputTask {
		t.Fatalf("chat must take the task lane: %+v", queued)
	}

	var src agentopsv1alpha1.SignalSource
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "src-chat"}, &src); err != nil {
		t.Fatal(err)
	}
	if src.Status.ReceivedTotal != 1 {
		t.Fatalf("receivedTotal = %d, want 1", src.Status.ReceivedTotal)
	}
}

// 7.2: an unclaimed chat source drops — and the person who typed is told,
// rather than only a condition changing somewhere they cannot see.
func TestUnclaimedChatSourceDropsAndTellsTheUser(t *testing.T) {
	mkChannel(t, "chan-unwired", "telegram")
	mkChatSource(t, "src-unwired", "chan-unwired")
	srv := apiServer()

	rec := chatSignal(t, srv, "src-unwired", "chan-unwired", "anyone there?")
	if rec.Code != 202 {
		t.Fatalf("chat signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if n := len(convsBoundTo(t, "chan-unwired")); n != 0 {
		t.Fatalf("unclaimed source must create no conversation, got %d", n)
	}
	// the reason reaches the originating surface as a send op
	rec = adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("expected a send op carrying the drop reason: %d", rec.Code)
	}
	var op chat.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != chat.OpSend || !strings.Contains(opBody(op), "src-unwired") {
		t.Fatalf("drop reason must name the unwired source: %+v", op)
	}
}

// 7.3: two Ready pipelines share a channel. Resolution is by CLAIM of the
// source, so creation order is irrelevant — this is the timestamp tiebreak
// this change exists to delete.
func TestResolutionIsByClaimNotCreationOrder(t *testing.T) {
	mkProfile(t, "prof-first")
	mkProfile(t, "prof-second")
	mkChannel(t, "chan-shared", "telegram")
	mkChatSource(t, "src-shared", "chan-shared")

	// created FIRST, shares the channel, but claims no chat source
	mkPipeline(t, "pipe-older", nil, []string{"chan-shared"}, "prof-first")
	reconcilePipeline(t, "pipe-older")
	// created SECOND, and it is the one claiming the chat source
	mkPipeline(t, "pipe-newer", []string{"src-shared"}, []string{"chan-shared"}, "prof-second")
	reconcilePipeline(t, "pipe-newer")

	srv := apiServer()
	if rec := chatSignal(t, srv, "src-shared", "chan-shared", "who answers?"); rec.Code != 202 {
		t.Fatalf("chat signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsBoundTo(t, "chan-shared")
	if len(convs) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(convs))
	}
	if got := convs[0].Spec.ProfileRef.Name; got != "prof-second" {
		t.Fatalf("profile = %q, want prof-second (the CLAIMANT, not the oldest pipeline)", got)
	}
}

// 7.4 named /channel/inbound's own reply-only contract (a missing threadId
// refused, an unknown thread not adopted) — REMOVED along with the route
// itself (channel-output-only design D-f, "Inbound messages enter through
// the shared router" in specs/channel-adapter-contract/spec.md's own
// REMOVED section): a channel is output-only now, so the route answers 410
// unconditionally and never looks at its body at all.
// TestRetiredRouteAnswers410NamingItsReplacement
// (platform/manager/internal/httpapi/acceptendpoints_test.go) is where that
// retirement is tested.

// 7.6: a command that only produces a response answers in place and creates
// nothing; an addressed pipeline still opens a conversation.
func TestChatCommandsAnswerWithoutCreatingConversations(t *testing.T) {
	mkProfile(t, "prof-cmd")
	mkChannel(t, "chan-cmd", "telegram")
	mkChatSource(t, "src-cmd", "chan-cmd")
	mkPipeline(t, "cmd-pipe", []string{"src-cmd"}, []string{"chan-cmd"}, "prof-cmd")
	reconcilePipeline(t, "cmd-pipe")
	srv := apiServer()

	if rec := chatSignal(t, srv, "src-cmd", "chan-cmd", "/agents"); rec.Code != 202 {
		t.Fatalf("/agents: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if n := len(convsBoundTo(t, "chan-cmd")); n != 0 {
		t.Fatalf("/agents must create no conversation, got %d", n)
	}
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("/agents must emit a send op: %d", rec.Code)
	}
	var op chat.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	if op.Kind != chat.OpSend || !strings.Contains(opBody(op), "/cmd-pipe") {
		t.Fatalf("listing must name addressable pipelines: %+v", op)
	}

	// an addressed pipeline still opens a conversation, on the pipeline named
	if rec := chatSignal(t, srv, "src-cmd", "chan-cmd", "/cmd-pipe check nodes"); rec.Code != 202 {
		t.Fatalf("addressed command: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsBoundTo(t, "chan-cmd")
	if len(convs) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(convs))
	}
	queued := queuedConvInputs(t, srv, convs[0].Name)
	if len(queued) != 1 {
		t.Fatalf("want 1 queued input, got %+v", queued)
	}
	if inputText(t, queued[0]) != "check nodes" {
		t.Fatalf("task payload: %+v", queued[0])
	}
	// An addressed command is a MESSAGE, and it is delivered to every surface
	// that did not display it — so it must arrive there with a speaker. Losing
	// the sender here made a person's own question anonymous on every other
	// surface AND in the conversation's record.
	if who := inputSender(t, queued[0]); who != "somebody@example.com" {
		t.Fatalf("an addressed command must keep who typed it: %q", who)
	}
}

// An addressed command (/<pipeline> <task>) is as much a person deliberately
// originating a conversation as a bare chat message is, so it is owed the
// same OriginReader stamp — the console's "Mine" scope reads exactly this
// field. This was the bug: HandleCommand's own conv-construction path
// (CreateTaskConversation) never wrote it, only the bare-chat lane in
// signals.go did, so every console conversation started by addressing a
// Pipeline or Coordinator by name silently dropped out of "Mine".
func TestAddressedCommandStampsOriginReader(t *testing.T) {
	mkProfile(t, "prof-origin-addr")
	mkChannel(t, "chan-origin-addr", "telegram")
	mkChatSource(t, "src-origin-addr", "chan-origin-addr")
	mkPipeline(t, "origin-addr-pipe", []string{"src-origin-addr"}, []string{"chan-origin-addr"}, "prof-origin-addr")
	reconcilePipeline(t, "origin-addr-pipe")
	srv := apiServer()

	rec := chatSignalWithReader(t, srv, "src-origin-addr", "chan-origin-addr",
		"/origin-addr-pipe check nodes", "sha256:addressed-reader")
	if rec.Code != 202 {
		t.Fatalf("addressed command: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsBoundTo(t, "chan-origin-addr")
	if len(convs) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(convs))
	}
	got := convs[0].Spec.OriginReader
	if got == nil || got.Channel != "chan-origin-addr" || got.Key != "sha256:addressed-reader" {
		t.Fatalf("an addressed command must stamp OriginReader exactly like the bare chat lane: %+v", got)
	}
}

// With no reader named — the adapter supplied none — an addressed command
// stamps no OriginReader, exactly as the bare chat lane does not either.
func TestAddressedCommandWithNoReaderStampsNone(t *testing.T) {
	mkProfile(t, "prof-origin-noreader")
	mkChannel(t, "chan-origin-noreader", "telegram")
	mkChatSource(t, "src-origin-noreader", "chan-origin-noreader")
	mkPipeline(t, "origin-noreader-pipe", []string{"src-origin-noreader"}, []string{"chan-origin-noreader"}, "prof-origin-noreader")
	reconcilePipeline(t, "origin-noreader-pipe")
	srv := apiServer()

	if rec := chatSignal(t, srv, "src-origin-noreader", "chan-origin-noreader",
		"/origin-noreader-pipe check nodes"); rec.Code != 202 {
		t.Fatalf("addressed command: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsBoundTo(t, "chan-origin-noreader")
	if len(convs) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(convs))
	}
	if convs[0].Spec.OriginReader != nil {
		t.Fatalf("no reader named means no OriginReader: %+v", convs[0].Spec.OriginReader)
	}
}

// A machine-posted task or an alert carries no reader at all, and must stamp
// no OriginReader whichever lane it lands in — a machine posting a task is
// not owed a read mark.
func TestMachinePostedTaskStampsNoOriginReader(t *testing.T) {
	mkProfile(t, "prof-origin-task")
	mkSignalSource(t, "src-origin-task", "am-origin-task", "")
	mkPipeline(t, "origin-task-pipe", []string{"src-origin-task"}, nil, "prof-origin-task")
	reconcilePipeline(t, "origin-task-pipe")

	rec := postSignal(t, apiServer().Handler(), testMasterToken, "src-origin-task", []map[string]any{
		{"initiationId": "task-1", "kind": "task", "payload": "run the thing"},
	})
	if rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var list agentopsv1alpha1.ConversationList
	if err := k8sClient.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for i := range list.Items {
		if list.Items[i].Spec.PipelineRef != nil && list.Items[i].Spec.PipelineRef.Name == "origin-task-pipe" {
			found = true
			if list.Items[i].Spec.OriginReader != nil {
				t.Fatalf("a machine-posted task must stamp no OriginReader: %+v", list.Items[i].Spec.OriginReader)
			}
		}
	}
	if !found {
		t.Fatal("want a conversation from the machine-posted task")
	}
}

// A chat conversation is titled by the QUESTION, not by the surface it arrived
// on. Falling back to the source name gave every conversation from one surface
// the same title, which makes a list of them unreadable and search useless.
func TestChatConversationIsTitledByTheMessage(t *testing.T) {
	mkProfile(t, "prof-title")
	mkChannel(t, "chan-title", "telegram")
	mkChatSource(t, "src-title", "chan-title")
	mkPipeline(t, "title-pipe", []string{"src-title"}, []string{"chan-title"}, "prof-title")
	reconcilePipeline(t, "title-pipe")
	srv := apiServer()

	if rec := chatSignal(t, srv, "src-title", "chan-title",
		"  why   is the api pod   crashlooping? "); rec.Code != 202 {
		t.Fatalf("chat signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsBoundTo(t, "chan-title")
	if len(convs) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(convs))
	}
	title := convs[0].Spec.Title
	if !strings.Contains(title, "why is the api pod crashlooping?") {
		t.Fatalf("title must come from the message, with whitespace collapsed: %q", title)
	}
	if strings.Contains(title, "src-title") {
		t.Fatalf("the source name is not a useful title for a question: %q", title)
	}

	// A long question (a distinct initiationId, so a SECOND conversation)
	// is kept WHOLE — length limits belong to the channel that knows them
	// (Telegram's own 128-char topic-name cap), never the manager. Still
	// verified valid UTF-8: a long multi-byte question must never come back
	// cut mid-character.
	long := strings.Repeat("почему ", 40)
	if rec := chatSignal(t, srv, "src-title", "chan-title", long); rec.Code != 202 {
		t.Fatalf("long chat signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	after := convsBoundTo(t, "chan-title")
	if len(after) != 2 {
		t.Fatalf("want 2 conversations after a second, distinct question, got %d", len(after))
	}
	var longTitle string
	for _, c := range after {
		if c.Name != convs[0].Name {
			longTitle = c.Spec.Title
		}
		if !utf8.ValidString(c.Spec.Title) {
			t.Fatalf("title was cut mid-character: %q", c.Spec.Title)
		}
	}
	if !strings.Contains(longTitle, strings.TrimSpace(long)) {
		t.Fatalf("a long title must be kept whole: %q", longTitle)
	}
}

// An ALERT keeps the source name: its payload is a machine document, and the
// source is the useful label there.
func TestAlertConversationKeepsTheSourceTitle(t *testing.T) {
	mkProfile(t, "prof-alerttitle")
	mkSignalSource(t, "src-alerttitle", "am-alerttitle", "")
	mkPipeline(t, "alerttitle-pipe", []string{"src-alerttitle"}, nil, "prof-alerttitle")
	reconcilePipeline(t, "alerttitle-pipe")

	rec := postSignal(t, apiServer().Handler(), testMasterToken, "src-alerttitle", []map[string]any{
		{"initiationId": "at-1", "labels": map[string]string{"alertname": "DiskFull"}, "payload": "disk is full"},
	})
	if rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var list agentopsv1alpha1.ConversationList
	_ = k8sClient.List(context.Background(), &list)
	found := false
	for i := range list.Items {
		if strings.Contains(list.Items[i].Spec.Title, "src-alerttitle") {
			found = true
		}
	}
	if !found {
		t.Fatal("an alert conversation should still be titled by its source")
	}
}

// 7.7: cooldown is OFF for chat — repeating yourself is not dedup.
func TestRepeatedChatTextCreatesTwoConversations(t *testing.T) {
	mkProfile(t, "prof-rep")
	mkChannel(t, "chan-rep", "telegram")
	mkChatSource(t, "src-rep", "chan-rep")
	mkPipeline(t, "rep-pipe", []string{"src-rep"}, []string{"chan-rep"}, "prof-rep")
	reconcilePipeline(t, "rep-pipe")
	srv := apiServer()

	for i := 0; i < 2; i++ {
		if rec := chatSignal(t, srv, "src-rep", "chan-rep", "same question"); rec.Code != 202 {
			t.Fatalf("chat signal %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	drainIngestTasks(t)
	if n := len(convsBoundTo(t, "chan-rep")); n != 2 {
		t.Fatalf("want 2 conversations (no cooldown, no grouping for chat), got %d", n)
	}
}

// 7.8: a chat signal that names no channel is unanswerable — refused at the
// door rather than accepted with its reply silently dropped.
func TestChatSignalWithoutChannelLabelIsRejected(t *testing.T) {
	mkChannel(t, "chan-nolabel", "telegram")
	mkChatSource(t, "src-nolabel", "chan-nolabel")
	srv := apiServer()

	rec := adapterReq(srv, "POST", "/signal/inbound", map[string]any{
		"source": "src-nolabel",
		"signals": []map[string]any{{
			"initiationId": "tg-nolabel", "kind": "chat", "payload": "hi",
		}},
	}, "test-adapter-token")
	if rec.Code != 400 {
		t.Fatalf("want 400, got %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "agentops.dev/channel") {
		t.Fatalf("rejection must name the missing label: %s", rec.Body.String())
	}
}
