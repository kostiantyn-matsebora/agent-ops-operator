package httpapi

// The HTTP edge of /signal/*: what the server itself owns — the contract
// header on every response, the token scope, and the thread lookup. Accepting
// and routing a signal is the signals module's (internal/signals); the accept
// handler is stubbed here so the header test has a 202 to read it off.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
)

// sigTestNamespace is the namespace every fixture in this file shares.
const sigTestNamespace = "agent-ops"

// sigServer builds a Server wired for /signal/inbound: a fake client seeded
// with the given objects. Publication only creates Signals, so the Signal
// status subresource is all it needs; the Router is the real one over the same
// client, for the chat commands that answer in place.
func sigServer(t *testing.T, objs ...client.Object) (*Server, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}, &agentopsv1alpha1.Signal{}).
		WithObjects(objs...).Build()
	acts := activity.New(64)
	store, runs, blobs := testConversations(t, c, sigTestNamespace), testRuns(t, c, sigTestNamespace), testBlobs(c, sigTestNamespace)
	// One shared Transport, exactly as cmd/manager wires a single command.Transport
	// into both the OpQueue and the Server's own accept step (busutil_test.go's
	// busServer, the "conv" queue's own fixture, follows the same rule) — the
	// in.signal queue handleSignalInbound now enqueues onto (async-signal-ingest)
	// needs the SAME value on s.Transport or acceptCommands has nothing to submit to.
	bus := memory.Open()
	commands := command.NewProcessor(nil)
	command.Plug(commands).Transport(bus).Lane(command.QueueConversation).Apply()
	if err := command.RegisterWithContext(commands, func(_ context.Context, in contract.AcceptInbound) (contract.Accepted, error) {
		for i := range in.Signals {
			if in.Signals[i].InitiationID == "" {
				return contract.Accepted{}, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "initiationId is required"}
			}
		}
		return contract.Accepted{InvocationID: "stub"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	q := &channelshandler.OpQueue{Conversations: store, Runs: runs, Registry: channelshandler.NewRegistry(), Activity: acts, Transport: bus}
	inq := testInputQueue(store)
	router := &convhandler.Router{Client: c, Reader: c, Conversations: store, Runs: runs, Blobs: blobs, Inputs: inq, Namespaces: kernel.Namespaces{Control: sigTestNamespace, Conversations: sigTestNamespace}, Activity: acts}
	s := &Server{Reader: c, Client: c, Conversations: store, Runs: runs, Blobs: blobs, Inputs: inq, Signals: testSignals(t, c, sigTestNamespace), Namespaces: kernel.Namespaces{Control: sigTestNamespace, Conversations: sigTestNamespace}, AdapterToken: "sig-test-master",
		Ops: q, Router: router, Activity: acts, Transport: bus, Commands: commands}
	attachPeers(t, s, q)
	return s, c
}

// sigTestSource is a minimal SignalSource fixture.
func sigTestSource(name, adapter string) *agentopsv1alpha1.SignalSource {
	src := &agentopsv1alpha1.SignalSource{}
	src.Name, src.Namespace = name, sigTestNamespace
	// A real apiserver assigns the UID the owner link is built from; the fake
	// client does not, so the fixture carries one.
	src.UID = types.UID("uid-" + name)
	src.Spec.Adapter = adapter
	return src
}

func chatChannelObj(name, adapter string) *agentopsv1alpha1.Channel {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = name, sigTestNamespace
	ch.Spec.Adapter = adapter
	return ch
}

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
	conv.UID = types.UID("uid-" + spec.Name)
	if err := c.Update(ctx, &conv); err != nil {
		t.Fatalf("stamp a UID on fixture conversation %q: %v", spec.Name, err)
	}
	rec, _, err := s.Conversations.Get(ctx, state.Key(spec.Name))
	if err != nil {
		t.Fatalf("reload fixture conversation %q: %v", spec.Name, err)
	}
	return rec
}

func postSig(s *Server, source string, signals []map[string]any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{fieldSource: source, "signals": signals})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/signal/inbound", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+s.AdapterToken)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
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
	req.Header.Set("Authorization", "Bearer "+channelsdomain.DeriveAdapterToken(s.AdapterToken, adapter.Name))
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
