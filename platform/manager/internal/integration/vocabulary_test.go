package integration

import (
	"encoding/json"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/cmd/manager/httpapi"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
)

// The vocabulary exists because a channel adapter holds NO Kubernetes access:
// it cannot read a Pipeline and never will, so the manager is the only thing
// that can tell a surface what is addressable.

func getVocabulary(t *testing.T, srv *httpapi.Server) channelsdomain.Vocabulary {
	t.Helper()
	rec := adapterReq(srv, "GET", "/channel/vocabulary", nil, "test-adapter-token")
	if rec.Code != 200 {
		t.Fatalf("vocabulary: %d %s", rec.Code, rec.Body.String())
	}
	var v channelsdomain.Vocabulary
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func opsPoll(t *testing.T, srv *httpapi.Server) (int, string) {
	t.Helper()
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token")
	return rec.Code, rec.Header().Get(httpapi.VocabularyRevisionHeader)
}

// The endpoint is reachable with the adapter token the contract already
// defines, and refused without one — no new grant, no new credential.
func TestVocabularyServedToAnAuthenticatedAdapter(t *testing.T) {
	srv := apiServer()
	if rec := adapterReq(srv, "GET", "/channel/vocabulary", nil, ""); rec.Code != 401 {
		t.Fatalf("unauthenticated vocabulary: %d, want 401", rec.Code)
	}
	v := getVocabulary(t, srv)
	if v.Revision == "" {
		t.Fatal("vocabulary carries no revision")
	}
	var builtins []string
	for _, e := range v.Entries {
		if e.Kind == channelsdomain.KindBuiltin {
			builtins = append(builtins, e.Name)
		}
	}
	for _, want := range []string{"pipelines", "help", "exit", "close"} {
		if !hasName(builtins, want) {
			t.Fatalf("builtin %q missing from %v", want, builtins)
		}
	}
	if hasName(builtins, "agents") {
		t.Fatalf("retired listing name published: %v", builtins)
	}
}

// The long-poll carries the revision on BOTH outcomes. That is what reaches an
// otherwise idle adapter without the manager dialing it — which it cannot do,
// since an adapter need not be addressable at all.
func TestOpsPollCarriesTheRevisionOnBothOutcomes(t *testing.T) {
	mkChannel(t, "vocab-chan", "telegram")
	srv := apiServer()

	code, rev := opsPoll(t, srv)
	if code != 204 {
		t.Fatalf("expected an empty poll, got %d", code)
	}
	if rev == "" {
		t.Fatal("empty poll carried no revision — an idle adapter never learns")
	}

	// The 204 must stay bodyless: giving it a body would change what every
	// adapter built before the vocabulary parses.
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Body.Len() != 0 {
		t.Fatalf("204 grew a body: %q", rec.Body.String())
	}

	// And on a delivered op.
	mkChatSource(t, "vocab-src", "vocab-chan")
	mkProfile(t, "vocab-profile")
	mkPipeline(t, "vocab-pipe", []string{"vocab-src"}, []string{"vocab-chan"}, "vocab-profile")
	reconcilePipeline(t, "vocab-pipe")
	if rec := chatSignal(t, srv, "vocab-src", "vocab-chan", "/"+convhandler.ListCommand); rec.Code != 202 {
		t.Fatalf("listing command: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	code, rev = opsPoll(t, srv)
	if code != 200 {
		t.Fatalf("expected a delivered op, got %d", code)
	}
	if rev == "" {
		t.Fatal("delivered op carried no revision")
	}
}

// A Pipeline becoming addressable changes the revision an adapter observes,
// with nothing pushed at it.
func TestReadyPipelineChangesTheObservedRevision(t *testing.T) {
	mkChannel(t, "rev-chan", "telegram")
	srv := apiServer()
	_, before := opsPoll(t, srv)

	mkChatSource(t, "rev-src", "rev-chan")
	mkProfile(t, "rev-profile")
	mkPipeline(t, "rev-pipe", []string{"rev-src"}, []string{"rev-chan"}, "rev-profile")
	reconcilePipeline(t, "rev-pipe")

	_, after := opsPoll(t, srv)
	if before == after {
		t.Fatalf("revision unchanged after a pipeline became Ready (%s)", before)
	}
	v := getVocabulary(t, srv)
	if v.Revision != after {
		t.Fatalf("header %q disagrees with the endpoint %q", after, v.Revision)
	}
	var found bool
	for _, e := range v.Entries {
		if e.Kind == channelsdomain.KindPipeline && e.Name == "rev-pipe" {
			found = true
			if e.Profile != "rev-profile" {
				t.Fatalf("profile not derived: %+v", e)
			}
		}
	}
	if !found {
		t.Fatalf("ready pipeline absent from the vocabulary: %+v", v.Entries)
	}
}

// An adapter that knows nothing of the vocabulary keeps working — every
// addition there is optional.
//
// THE VERSION STILL HAS NOT MOVED FOR THIS REASON, and structured-agent-output
// is why that is worth restating: it briefly went to 3 to carry a parsed
// `blocks[]`, and the field was removed when parsing moved into the adapters.
// A body that was markdown is now markdown plus a block grammar, read by the
// component that already read the markdown — nothing was added to the wire.
// conversation-identity moved it to 3 for an unrelated reason (the renamed
// correlation id). channel-output-only's design D-f moved it again, to 4,
// for the channel contract's own 3.0.0→4.0.0 bump — but ONLY for one manager
// release does an adapter still sending the retired wire value 3 keep
// working, via channelsdomain.PreviousContractVersion/RetiredRoutesGraceOver
// (server.go's contractOK) rather than forever, so this guard now pins 4 as
// the CURRENT value and drives 3 only to prove the grace period, not
// permanence.
func TestVocabularyIsPurelyAdditiveForOlderAdapters(t *testing.T) {
	mkChannel(t, "old-chan", "telegram")
	srv := apiServer()
	rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token")
	if rec.Code != 204 {
		t.Fatalf("an older adapter's wire value must still be accepted during the grace period: %d %s",
			rec.Code, rec.Body.String())
	}
	if channelsdomain.ContractVersion != "4" {
		t.Fatalf("contract version moved to %q — update this guard deliberately, not incidentally",
			channelsdomain.ContractVersion)
	}
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=4&wait=0", nil, "test-adapter-token"); rec.Code != 204 {
		t.Fatalf("the current wire value must be accepted too: %d %s", rec.Code, rec.Body.String())
	}
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=1&wait=0", nil, "test-adapter-token"); rec.Code != 400 {
		t.Fatalf("contract handshake weakened: %d", rec.Code)
	}
}

func hasName(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}

// TestPreVocabularyAdapterIsUnaffected is the backward-compatibility claim,
// exercised end to end rather than asserted.
//
// It drives the contract EXACTLY as an adapter built before any of this
// existed: contract=3, no vocabulary fetch, no header read, no choices
// rendered. Every step must behave as it did, because that is what "additive"
// has to mean for anyone who does not upgrade in step with the manager.
func TestPreVocabularyAdapterIsUnaffected(t *testing.T) {
	mkChannel(t, "legacy-chan", "telegram")
	mkChatSource(t, "legacy-src", "legacy-chan")
	mkProfile(t, "legacy-profile")
	mkPipeline(t, "legacy-pipe", []string{"legacy-src"}, []string{"legacy-chan"}, "legacy-profile")
	reconcilePipeline(t, "legacy-pipe")
	srv := apiServer()

	assertHandshakeUnchanged(t, srv)

	// A conversation still originates from a chat signal, addressed form and
	// all, with no knowledge of anything added here.
	if rec := chatSignal(t, srv, "legacy-src", "legacy-chan", "/legacy-pipe check the disk"); rec.Code != 202 {
		t.Fatalf("addressed command: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if n := len(convsBoundTo(t, "legacy-chan")); n != 1 {
		t.Fatalf("want one conversation, got %d", n)
	}

	// A command whose whole result is a reply still produces a send op — the
	// path an older adapter meets most often. Note it asks with the RETIRED
	// listing name, which such an adapter is the likeliest thing to send.
	if rec := chatSignal(t, srv, "legacy-src", "legacy-chan", "/"+convhandler.RetiredListCommand); rec.Code != 202 {
		t.Fatalf("retired listing name: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)

	assertOpsArriveInParsableShape(t, srv)

	// The contract version is pinned deliberately (channel-output-only's
	// design D-f moved it to 4). This test still drives the RETIRED wire
	// value 3 throughout — an adapter pinning it keeps working for the one
	// manager release the grace period covers.
	if channelsdomain.ContractVersion != "4" {
		t.Fatalf("contract version is now %q — this test drives %q", channelsdomain.ContractVersion, "3")
	}
}

// assertHandshakeUnchanged: contract 3 is served, contract 1 refused.
func assertHandshakeUnchanged(t *testing.T, srv *httpapi.Server) {
	t.Helper()
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token"); rec.Code != 204 {
		t.Fatalf("empty poll: %d, want 204", rec.Code)
	}
	if rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=1&wait=0", nil, "test-adapter-token"); rec.Code != 400 {
		t.Fatalf("contract 1 must still be refused, got %d", rec.Code)
	}
}

// assertOpsArriveInParsableShape: ops still arrive in the shape an older
// adapter parses — a typed message with a body, and the fields it already
// knew — and completing one is unchanged.
func assertOpsArriveInParsableShape(t *testing.T, srv *httpapi.Server) {
	t.Helper()
	var sawSend bool
	for i := 0; i < 8; i++ {
		rec := adapterReq(srv, "GET", "/channel/ops?adapter=telegram&contract=3&wait=0", nil, "test-adapter-token")
		if rec.Code == 204 {
			break
		}
		var op channelshandler.Op
		if err := json.Unmarshal(rec.Body.Bytes(), &op); err != nil {
			t.Fatalf("an older adapter must be able to parse every op: %v", err)
		}
		if op.Kind == channelsdomain.OpSend {
			sawSend = true
			assertSendOpHasRenderableMessage(t, op)
		}
		if rec := adapterReq(srv, "POST", "/channel/ops/"+op.ID+"/done",
			map[string]string{"threadId": "t-1"}, "test-adapter-token"); rec.Code >= 400 {
			t.Fatalf("completing an op: %d %s", rec.Code, rec.Body.String())
		}
	}
	if !sawSend {
		t.Fatal("no send op reached the adapter at all")
	}
}

func assertSendOpHasRenderableMessage(t *testing.T, op channelshandler.Op) {
	t.Helper()
	if op.Message == nil || op.Message.Kind == "" {
		t.Fatalf("send op lost its typed message: %+v", op)
	}
	if op.Message.Body == "" {
		t.Fatalf("contract=3 adapter got a message with no body to render: %+v", op.Message)
	}
}
