package httpapi

import (
	"context"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state/kube"
)

func stateTestScheme(t *testing.T) *runtime.Scheme {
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

// testConversations, testRuns, testBlobs and testSignals are the kube backend
// over a test's fake client, one per Stores field a Server test needs — the
// same mapping the manager runs, with no envtest.
func testConversations(t *testing.T, c client.WithWatch, ns string) state.Collection[state.ConversationRecord] {
	t.Helper()
	coll, err := kube.Open(c, ns, kube.ConversationLayout())
	if err != nil {
		t.Fatal(err)
	}
	return coll
}

func testRuns(t *testing.T, c client.WithWatch, ns string) state.Appended[state.ConversationRecord, state.Run] {
	t.Helper()
	runs, err := kube.OpenAppended(c, ns, kube.RunsLayout())
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func testBlobs(c client.WithWatch, ns string) state.Blobs { return kube.OpenBlobs(c, ns) }

func testSignals(t *testing.T, c client.WithWatch, ns string) state.Expiring[state.SignalRecord] {
	t.Helper()
	signals, err := kube.OpenExpiring(c, ns, kube.SignalLayout())
	if err != nil {
		t.Fatal(err)
	}
	return signals
}

func testAdapterState(t *testing.T, c client.WithWatch, ns string) state.Collection[string] {
	t.Helper()
	coll, err := kube.OpenAdapterState(c, ns)
	if err != nil {
		t.Fatal(err)
	}
	return coll
}

// Malformed JSON bodies are refused the same way here as everywhere else --
// but both handlers resolve the channel FIRST, so covering them needs a
// real (fake) Reader, not the zero-value Server the other two call sites
// take.
func TestStateHandlersRefuseAMalformedBodyOnceTheChannelResolves(t *testing.T) {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace, ch.Spec.Adapter = "c1", "agent-ops", "slack"
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).WithObjects(ch).Build()
	s := &Server{Reader: c, Conversations: testConversations(t, c, "agent-ops"), Namespaces: namespace.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}}

	t.Run("handleStatePut", func(t *testing.T) {
		req := httptest.NewRequest("PUT", "/channel/c1/state/key", strings.NewReader("{not json"))
		req.SetPathValue("channel", "c1")
		req.SetPathValue("key", "key")
		rec := httptest.NewRecorder()
		s.handleStatePut(rec, req)
		if rec.Code != 400 {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), errInvalidJSON) {
			t.Fatalf("body = %q, want it to name the parse failure", rec.Body.String())
		}
	})

	t.Run("handleChannelStatus", func(t *testing.T) {
		req := httptest.NewRequest("PUT", "/channel/c1/status", strings.NewReader("{not json"))
		req.SetPathValue("name", "c1")
		rec := httptest.NewRecorder()
		s.handleChannelStatus(rec, req)
		if rec.Code != 400 {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), errInvalidJSON) {
			t.Fatalf("body = %q, want it to name the parse failure", rec.Body.String())
		}
	})
}

// WorkspaceOwnerID/RepoContext (member-shared-workspace) read back on the
// state wire exactly as every other snapshotted field does: set round-trips,
// and an own-owner record with no sharing reads back empty rather than
// defaulting to its own ID here — that reading (a reader like housekeeping
// treating absence as "its own owner") is out of this surface's scope.
func TestConversationSpecWireCarriesWorkspaceOwnerIDAndRepoContext(t *testing.T) {
	t.Run("set", func(t *testing.T) {
		rec := &state.ConversationRecord{
			ProfileRef:       "default",
			WorkspaceOwnerID: "owner-conv-uid-1",
			RepoContext:      "omit",
		}
		spec := conversationSpecWire(context.Background(), nil, rec)
		if spec.WorkspaceOwnerID != "owner-conv-uid-1" {
			t.Fatalf("WorkspaceOwnerID = %q, want %q", spec.WorkspaceOwnerID, "owner-conv-uid-1")
		}
		if spec.RepoContext != "omit" {
			t.Fatalf("RepoContext = %q, want %q", spec.RepoContext, "omit")
		}
	})

	t.Run("unset reads as empty, not as its own id", func(t *testing.T) {
		rec := &state.ConversationRecord{ProfileRef: "default"}
		spec := conversationSpecWire(context.Background(), nil, rec)
		if spec.WorkspaceOwnerID != "" {
			t.Fatalf("WorkspaceOwnerID = %q, want empty", spec.WorkspaceOwnerID)
		}
		if spec.RepoContext != "" {
			t.Fatalf("RepoContext = %q, want empty", spec.RepoContext)
		}
	})
}

// TestConversationSpecWireLogsAndSkipsAQueueReadFailure covers
// conversationSpecWire's own error branch reading the queue's own head
// (convinput.Waiting): a transient bus failure must be logged and skipped,
// never propagated — this wire render has no error return to carry it, and
// the legacy Spec.Inputs dual read (task 4) is still a true answer on its
// own.
func TestConversationSpecWireLogsAndSkipsAQueueReadFailure(t *testing.T) {
	rec := &state.ConversationRecord{Name: "conv-1", ProfileRef: "default"}
	spec := conversationSpecWire(context.Background(), failingPeekWorkBus{memory.Open()}, rec)
	if len(spec.Inputs) != 0 { //nolint:staticcheck // asserting the dual-read wire render, not writing the legacy field
		t.Fatalf("a failed queue read must render no queued inputs, got %+v", spec.Inputs) //nolint:staticcheck // same dual-read render
	}
}

// TestConversationSpecWireAppendsAQueuedInputAlongsideTheLegacyOnes covers
// conversationSpecWire's own success path appending the queue's own head
// (convinput.Waiting) to spec.Inputs — task 4's dual read, rendering a
// freshly submitted input (never on the legacy record at all) on the same
// wire shape a pre-migration record's own Spec.Inputs already used.
func TestConversationSpecWireAppendsAQueuedInputAlongsideTheLegacyOnes(t *testing.T) {
	bus := memory.Open()
	if _, err := convinput.Submit(context.Background(), bus, "conv-1", "q1",
		state.InputItem{ID: "q1", Type: state.InputTask, Payload: "queued"}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := &state.ConversationRecord{
		Name: "conv-1", ProfileRef: "default",
		Inputs: []state.InputItem{{ID: "legacy-1", Type: state.InputTask, Payload: "legacy"}}, //nolint:staticcheck // the fixture deliberately seeds the legacy field this dual read also renders
	}
	spec := conversationSpecWire(context.Background(), bus, rec)
	if len(spec.Inputs) != 2 || spec.Inputs[0].ID != "legacy-1" || spec.Inputs[1].ID != "q1" { //nolint:staticcheck // asserting the dual-read wire render, not writing the legacy field
		t.Fatalf("want the legacy input followed by the queued one, got %+v", spec.Inputs) //nolint:staticcheck // same dual-read render
	}
}

// A feed the backend ends on its own (a watch that errored on a stale resume
// point closes its channel early) must tell the reader to relist, not just
// close: a reader reconnecting from the same point would be refused for ever.
func TestStreamSSESendsResyncWhenTheBackendEndsTheFeed(t *testing.T) {
	s := &Server{}
	open := func(ctx context.Context, since state.Revision) (<-chan sseFrame, error) {
		ch := make(chan sseFrame)
		close(ch)
		return ch, nil
	}
	rec := httptest.NewRecorder()
	s.streamSSE(rec, httptest.NewRequest("GET", "/state/conversations/stream?since=12", nil), open)
	if body := rec.Body.String(); !strings.Contains(body, "event: resync") {
		t.Fatalf("a feed the backend ended must end with a resync frame, got %q", body)
	}
}

func TestStreamSSEEndsQuietlyWhenTheReaderLeaves(t *testing.T) {
	s := &Server{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	open := func(ctx context.Context, since state.Revision) (<-chan sseFrame, error) {
		return make(chan sseFrame), nil
	}
	rec := httptest.NewRecorder()
	s.streamSSE(rec, httptest.NewRequest("GET", "/state/conversations/stream", nil).WithContext(ctx), open)
	if strings.Contains(rec.Body.String(), "resync") {
		t.Fatalf("a reader that left must not be sent a resync: %q", rec.Body.String())
	}
}
