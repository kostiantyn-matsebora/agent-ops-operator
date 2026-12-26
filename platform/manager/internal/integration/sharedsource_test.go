// Shared signal sources: a source is listed by as many Ready pipelines as the
// adopter likes, and a signal there opens a conversation on EVERY one of them.
// The one lane that does not fan out is a bare chat message — a person asked
// one question and is owed one answer, so ambiguity is refused with the choices
// rather than answered twice.
package integration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
)

// convsFromPipeline lists conversations whose recorded origin is this pipeline.
func convsFromPipeline(t *testing.T, pipeline string) []agentopsv1alpha1.Conversation {
	t.Helper()
	var list agentopsv1alpha1.ConversationList
	if err := k8sClient.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	var out []agentopsv1alpha1.Conversation
	for i := range list.Items {
		if ref := list.Items[i].Spec.PipelineRef; ref != nil && ref.Name == pipeline {
			out = append(out, list.Items[i])
		}
	}
	return out
}

// One alert on a source two pipelines watch opens TWO conversations, each with
// its own profile — and spends the source's cooldown exactly once, so the
// second pipeline is not starved by the first having "used up" the id.
func TestSharedAlertSourceFansOutToEveryPipeline(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-fan-a")
	mkProfile(t, "prof-fan-b")
	mkSignalSource(t, "src-fan", "am-fan", "")
	mkPipeline(t, "fan-a", []string{"src-fan"}, nil, "prof-fan-a")
	mkPipeline(t, "fan-b", []string{"src-fan"}, nil, "prof-fan-b")
	reconcilePipeline(t, "fan-a")
	reconcilePipeline(t, "fan-b")
	h := apiServer().Handler()

	rec := postSignal(t, h, testMasterToken, "src-fan", []map[string]any{
		{"initiationId": "fan-1", "labels": map[string]string{"alertname": "DiskFull"}, "payload": "disk is full"},
	})
	if rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	// one SIGNAL accepted; the fan-out onto two CONVERSATIONS is the consumer's
	if out["queued"] != float64(1) {
		t.Fatalf("want queued 1, got %v", out)
	}
	drainIngestTasks(t)

	a, b := convsFromPipeline(t, "fan-a"), convsFromPipeline(t, "fan-b")
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("each pipeline needs its own conversation: fan-a=%d fan-b=%d", len(a), len(b))
	}
	if a[0].Spec.ProfileRef.Name != "prof-fan-a" || b[0].Spec.ProfileRef.Name != "prof-fan-b" {
		t.Fatalf("each conversation runs its OWN pipeline's profile: %q / %q",
			a[0].Spec.ProfileRef.Name, b[0].Spec.ProfileRef.Name)
	}

	// cooldown is per-SOURCE and evaluated once, above the fan-out
	var src agentopsv1alpha1.SignalSource
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "src-fan"}, &src); err != nil {
		t.Fatal(err)
	}
	if len(src.Status.Cooldown) != 1 || src.Status.Cooldown[0].InitiationID != "fan-1" {
		t.Fatalf("one initiationId, one cooldown entry: %+v", src.Status.Cooldown)
	}
	if src.Status.ReceivedTotal != 1 {
		t.Fatalf("receivedTotal counts SIGNALS, not conversations: %d", src.Status.ReceivedTotal)
	}

	// a re-delivery inside the window reaches NEITHER pipeline
	if rec := postSignal(t, h, testMasterToken, "src-fan", []map[string]any{
		{"initiationId": "fan-1", "labels": map[string]string{"alertname": "DiskFull"}, "payload": "still full"},
	}); rec.Code != 202 {
		t.Fatalf("re-delivery: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if n := len(convsFromPipeline(t, "fan-a")) + len(convsFromPipeline(t, "fan-b")); n != 2 {
		t.Fatalf("a suppressed initiationId must open nothing new, got %d conversation(s)", n)
	}
}

// Two pipelines fanning out adopt the SAME initiationId as each of their own
// conversations' correlationId. The recorded origin (pipelineRef) is what
// keeps the second pipeline's next signal out of the first pipeline's
// conversation — without it, a repeat would land under the wrong profile
// with the wrong tools (pipeline-model: "Fanned-out conversations do not
// merge").
func TestFannedOutConversationsNeverMerge(t *testing.T) {
	mkProfile(t, "prof-merge-a")
	mkProfile(t, "prof-merge-b")
	mkSignalSource(t, "src-merge", "am-merge", "")
	mkPipeline(t, "merge-a", []string{"src-merge"}, nil, "prof-merge-a")
	mkPipeline(t, "merge-b", []string{"src-merge"}, nil, "prof-merge-b")
	reconcilePipeline(t, "merge-a")
	reconcilePipeline(t, "merge-b")
	h := apiServer().Handler()

	if rec := postSignal(t, h, testMasterToken, "src-merge", []map[string]any{
		{"initiationId": "merge-1", "labels": map[string]string{"alertname": "Flapping"}, "payload": "first"},
	}); rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)

	a, b := convsFromPipeline(t, "merge-a"), convsFromPipeline(t, "merge-b")
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("each pipeline must adopt its OWN conversation for the id: a=%d b=%d", len(a), len(b))
	}
	if a[0].Name == b[0].Name {
		t.Fatal("the two pipelines shared one conversation — provenance scoping is not applied")
	}
	if a[0].Spec.CorrelationID != "merge-1" || b[0].Spec.CorrelationID != "merge-1" {
		t.Fatalf("both adopt the SAME initiationId as their own correlationId: a=%q b=%q",
			a[0].Spec.CorrelationID, b[0].Spec.CorrelationID)
	}

	// A repeat of the SAME id, once each conversation already has a session
	// (so equality routing — not cooldown — is what is under test here): give
	// both a session directly, then feed the field index a FRESH lookup by
	// clearing this process's cooldown record for the id.
	for _, conv := range []*agentopsv1alpha1.Conversation{&a[0], &b[0]} {
		patch := client.MergeFrom(conv.DeepCopy())
		conv.Status.SessionID = "sess-" + conv.Name
		if err := k8sClient.Status().Patch(context.Background(), conv, patch); err != nil {
			t.Fatal(err)
		}
		waitForRoutingCacheToObserve(t, conv, conv.ResourceVersion)
	}
	// a fresh httpapi.Server stands in for "outside cooldown" without waiting
	// out the real window — but its cooldown map recovers from the source's
	// durable record on first use, so that record must itself look expired.
	backdateCooldown(t, "src-merge", "merge-1")
	h2 := apiServer().Handler()
	if rec := postSignal(t, h2, testMasterToken, "src-merge", []map[string]any{
		{"initiationId": "merge-1", "labels": map[string]string{"alertname": "Flapping"}, "payload": "second"},
	}); rec.Code != 202 {
		t.Fatalf("second delivery: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var afterA, afterB agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: a[0].Name}, &afterA); err != nil {
		t.Fatal(err)
	}
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: b[0].Name}, &afterB); err != nil {
		t.Fatal(err)
	}
	if len(afterA.Spec.Inputs) != 2 || afterA.Spec.Inputs[1].Type != agentopsv1alpha1.InputRecurrence {
		t.Fatalf("merge-a's own conversation must receive the repeat as a recurrence: %+v", afterA.Spec.Inputs)
	}
	if len(afterB.Spec.Inputs) != 2 || afterB.Spec.Inputs[1].Type != agentopsv1alpha1.InputRecurrence {
		t.Fatalf("merge-b's own conversation must receive the repeat as a recurrence: %+v", afterB.Spec.Inputs)
	}
	if n := len(convsFromPipeline(t, "merge-a")) + len(convsFromPipeline(t, "merge-b")); n != 2 {
		t.Fatalf("neither pipeline's repeat may create or reach the other's conversation, got %d total", n)
	}
}

// A conversation predating correlationId is structurally invisible to
// equality routing — its empty id never enters the field index — so a
// repeat of the id it would once have groupable under opens a NEW
// conversation instead, leaving the legacy one untouched
// (conversation-provenance: "A legacy conversation is never matched").
func TestLegacyConversationIsNeverMatchedByEqualityRouting(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-oldconv")
	mkSignalSource(t, "src-legacy", "am-legacy", "")
	mkPipeline(t, "legacy-a", []string{"src-legacy"}, nil, "prof-oldconv")
	reconcilePipeline(t, "legacy-a")
	h := apiServer().Handler()

	if rec := postSignal(t, h, testMasterToken, "src-legacy", []map[string]any{
		{"initiationId": "leg-1", "labels": map[string]string{"alertname": "Legacy"}, "payload": "first"},
	}); rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsFromPipeline(t, "legacy-a")
	if len(convs) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(convs))
	}
	// Clear correlationId to stand in for a conversation created before the
	// field existed — it is then structurally absent from the field index.
	legacy := convs[0]
	patch := client.MergeFrom(legacy.DeepCopy())
	legacy.Spec.CorrelationID = ""
	if err := k8sClient.Patch(ctx, &legacy, patch); err != nil {
		t.Fatal(err)
	}
	waitForRoutingCacheToObserve(t, &legacy, legacy.ResourceVersion)

	// A fresh server: a repeat of "leg-1" on the SAME handler would be
	// suppressed by cooldown before routing ever ran, which would prove
	// nothing about equality routing itself — but a fresh server's cooldown
	// map recovers straight from the source's durable record, so that record
	// must itself look expired too.
	backdateCooldown(t, "src-legacy", "leg-1")
	h2 := apiServer().Handler()
	if rec := postSignal(t, h2, testMasterToken, "src-legacy", []map[string]any{
		{"initiationId": "leg-1", "labels": map[string]string{"alertname": "Legacy"}, "payload": "second"},
	}); rec.Code != 202 {
		t.Fatalf("second signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var afterLegacy agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: legacy.Name}, &afterLegacy); err != nil {
		t.Fatal(err)
	}
	if len(afterLegacy.Spec.Inputs) != 1 {
		t.Fatalf("the legacy conversation must be left untouched: %d inputs", len(afterLegacy.Spec.Inputs))
	}
	if n := len(convsFromPipeline(t, "legacy-a")); n != 2 {
		t.Fatalf("a repeat of the id must adopt a NEW conversation beside the legacy one, got %d total", n)
	}
}

// Attribution is a READ, not a guess. Two pipelines wired identically used to be
// indistinguishable — both conversations showed as unattributed.
func TestAttributionIsExactForIdenticallyWiredPipelines(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-twin")
	mkChannel(t, "chan-twin", "telegram")
	mkSignalSource(t, "src-twin", "am-twin", "")
	mkPipeline(t, "twin-a", []string{"src-twin"}, []string{"chan-twin"}, "prof-twin")
	mkPipeline(t, "twin-b", []string{"src-twin"}, []string{"chan-twin"}, "prof-twin")
	reconcilePipeline(t, "twin-a")
	reconcilePipeline(t, "twin-b")
	h := apiServer().Handler()

	if rec := postSignal(t, h, testMasterToken, "src-twin", []map[string]any{
		{"initiationId": "twin-1", "labels": map[string]string{"alertname": "Twin"}, "payload": "x"},
	}); rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	for _, name := range []string{"twin-a", "twin-b"} {
		convs := convsFromPipeline(t, name)
		if len(convs) != 1 {
			t.Fatalf("%s: want 1 conversation, got %d", name, len(convs))
		}
		p := claimants.PipelineForConversation(ctx, k8sClient, ns, recOf(t, convs[0].Name))
		if p == nil || p.Name != name {
			t.Fatalf("%s: attribution must read the recorded origin, got %v", name, p)
		}
	}
}

// A bare message on a surface two pipelines serve is refused with the choices —
// it creates nothing, wakes neither agent, and teaches the addressed form.
func TestAmbiguousBareChatMessageIsRefusedWithTheChoices(t *testing.T) {
	mkProfile(t, "prof-amb-a")
	mkProfile(t, "prof-amb-b")
	mkChannel(t, "chan-amb", "telegram")
	mkChatSource(t, "src-amb", "chan-amb")
	mkPipeline(t, "amb-a", []string{"src-amb"}, []string{"chan-amb"}, "prof-amb-a")
	mkPipeline(t, "amb-b", []string{"src-amb"}, []string{"chan-amb"}, "prof-amb-b")
	reconcilePipeline(t, "amb-a")
	reconcilePipeline(t, "amb-b")
	srv := apiServer()

	rec := chatSignal(t, srv, "src-amb", "chan-amb", "who is on call?")
	if rec.Code != 202 {
		t.Fatalf("chat signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if n := len(convsBoundTo(t, "chan-amb")); n != 0 {
		t.Fatalf("an ambiguous message must create nothing, got %d conversation(s)", n)
	}

	// the refusal reaches the surface and names EVERY server with its profile
	rec = adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("the refusal must reach the surface: %d", rec.Code)
	}
	var op channelshandler.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	body := opBody(op)
	for _, want := range []string{"/amb-a", "/amb-b", "prof-amb-a", "prof-amb-b", "/" + convhandler.ListCommand} {
		if !strings.Contains(body, want) {
			t.Fatalf("the refusal must carry %q — it is the teaching moment: %q", want, body)
		}
	}
	if strings.Contains(body, "agents serve this chat") {
		t.Fatalf("the refusal calls pipelines agents: %q", body)
	}

	// THE MOMENT CONTROLS EARN MOST. The person has already typed their task,
	// so a surface with controls can send THAT text to the pipeline they pick.
	// The manager states the offer; how it looks is the adapter's business.
	got := map[string]string{}
	for _, c := range op.Message.Choices {
		got[c.Label] = c.Command
	}
	if len(got) != 2 || got["amb-a"] != "/amb-a" || got["amb-b"] != "/amb-b" {
		t.Fatalf("refusal must offer each server as a choice, got %v", got)
	}
	// ...and it is LINKED to the message that provoked it, which is what lets a
	// selection carry the original forward with nothing held in between.
	if op.Message.InReplyTo != chatMessageHandle {
		t.Fatalf("refusal not linked to the original message: %q", op.Message.InReplyTo)
	}
}

// `/agents` and the console's typeahead answer the same question, so they must
// answer it the same way: Ready pipelines, each with its answering profile. The
// console side pins its half in console/agents_test.go; this pins the command's.
func TestAgentsListingMatchesWhatTheTypeaheadOffers(t *testing.T) {
	mkProfile(t, "prof-list-a")
	mkProfile(t, "prof-list-b")
	mkChannel(t, "chan-list", "telegram")
	mkChatSource(t, "src-list", "chan-list")
	mkPipeline(t, "list-ready", []string{"src-list"}, []string{"chan-list"}, "prof-list-a")
	reconcilePipeline(t, "list-ready")
	// dangling profile → Ready=False, so it is addressable by nothing useful
	mkPipeline(t, "list-broken", nil, []string{"chan-list"}, "no-such-profile")
	reconcilePipeline(t, "list-broken")
	srv := apiServer()

	if rec := chatSignal(t, srv, "src-list", "chan-list", "/agents"); rec.Code != 202 {
		t.Fatalf("/agents: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("/agents must emit a send op: %d", rec.Code)
	}
	var op channelshandler.Op
	_ = json.Unmarshal(rec.Body.Bytes(), &op)
	body := opBody(op)
	if !strings.Contains(body, "/list-ready") {
		t.Fatalf("a Ready pipeline must be listed: %q", body)
	}
	if !strings.Contains(body, "prof-list-a") {
		t.Fatalf("each entry carries its profile, as the typeahead does: %q", body)
	}
	if strings.Contains(body, "list-broken") {
		t.Fatalf("an unready pipeline must not be offered: %q", body)
	}
}

// Addressing is independent of how many pipelines serve the surface: it
// resolves by NAME and consults no source refs.
func TestAddressingWorksWithSeveralServers(t *testing.T) {
	mkProfile(t, "prof-addr-a")
	mkProfile(t, "prof-addr-b")
	mkChannel(t, "chan-addr", "telegram")
	mkChatSource(t, "src-addr", "chan-addr")
	mkPipeline(t, "addr-a", []string{"src-addr"}, []string{"chan-addr"}, "prof-addr-a")
	mkPipeline(t, "addr-b", []string{"src-addr"}, []string{"chan-addr"}, "prof-addr-b")
	reconcilePipeline(t, "addr-a")
	reconcilePipeline(t, "addr-b")
	srv := apiServer()

	for _, tc := range []struct{ pipeline, profile string }{
		{"addr-a", "prof-addr-a"},
		{"addr-b", "prof-addr-b"},
	} {
		if rec := chatSignal(t, srv, "src-addr", "chan-addr",
			"/"+tc.pipeline+" check nodes"); rec.Code != 202 {
			t.Fatalf("addressed to %s: %d %s", tc.pipeline, rec.Code, rec.Body.String())
		}
		drainIngestTasks(t)
		convs := convsFromPipeline(t, tc.pipeline)
		if len(convs) != 1 {
			t.Fatalf("%s: want 1 conversation, got %d", tc.pipeline, len(convs))
		}
		if convs[0].Spec.ProfileRef.Name != tc.profile {
			t.Fatalf("%s answered with profile %q", tc.pipeline, convs[0].Spec.ProfileRef.Name)
		}
	}
}

// THE OBVIOUS WAY TO IMPLEMENT THIS WRONG. A reply inside a thread carries a
// conversationId, arrives on /signal/inbound as an ADDRESSED reply (design
// D-i), and bypasses the claim/admit/route machinery entirely — so it needs
// no prefix even where a bare general-surface message would be refused.
func TestThreadReplyNeedsNoAddressOnASharedSurface(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "prof-thread")
	mkChannel(t, "chan-thread", "tg-thread")
	mkChatSource(t, "src-thread", "chan-thread")
	mkPipeline(t, "thread-a", []string{"src-thread"}, []string{"chan-thread"}, "prof-thread")
	mkPipeline(t, "thread-b", []string{"src-thread"}, []string{"chan-thread"}, "prof-thread")
	reconcilePipeline(t, "thread-a")
	reconcilePipeline(t, "thread-b")
	srv := apiServer()

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "thread-conv", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-thread"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-thread"}}
	conv.Spec.PipelineRef = &agentopsv1alpha1.ObjectRef{Name: "thread-a"}
	// an addressed reply (design D-i) needs a correlationId to reply
	// against — real origination would have set one; this fixture must too.
	conv.Spec.CorrelationID = "corr-thread-1"
	if err := k8sClient.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(conv.DeepCopy())
	conv.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "chan-thread", ThreadID: "7000"}}
	if err := k8sClient.Status().Patch(ctx, conv, patch); err != nil {
		t.Fatal(err)
	}

	// An ADDRESSED reply now (design D-i), migrated off the retired
	// POST /channel/inbound's threadId shape (design D-f) — the thread
	// binding above is proved by conv.BoundTo("chan-thread") instead.
	rec := addressedReply(t, srv, addressedReplySpec{
		Source: "src-thread", Channel: "chan-thread", CorrelationID: conv.Spec.CorrelationID, ConversationID: string(conv.UID), Text: "and the disks?",
	})
	if rec.Code != 202 {
		t.Fatalf("threaded reply: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	var after agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "thread-conv"}, &after); err != nil {
		t.Fatal(err)
	}
	if got := inputsOf(t, &after); len(got) != 1 || got[0].Type != agentopsv1alpha1.InputReply {
		t.Fatalf("a prefix-free thread reply must be appended as an input: %+v", got)
	}
}
