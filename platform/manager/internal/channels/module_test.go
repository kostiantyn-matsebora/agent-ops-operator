package channels_test

import (
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	commandbusmemory "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/modtest"
)

const moduleNS = "agent-ops"

// composed is the channels module started alone over the memory bus, its
// conversation state over a fake cluster.
func composed(t *testing.T) *modtest.Host {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	conversations, err := kube.Open(c, moduleNS, kube.ConversationLayout())
	if err != nil {
		t.Fatal(err)
	}
	runs, err := kube.OpenAppended(c, moduleNS, kube.RunsLayout())
	if err != nil {
		t.Fatal(err)
	}
	registry := channels.NewRegistry()
	h := modtest.New(t)
	h.Compose(channels.Name, channels.Entry(channels.Deps{
		Client: c, Reader: c, Scheme: scheme, Namespaces: kernel.Namespaces{Control: moduleNS, Conversations: moduleNS},
		Ops: channels.NewQueue(channels.QueueDeps{
			Conversations: conversations, Runs: runs, Registry: registry, Transport: commandbusmemory.Open(),
		}),
		Conversations: conversations, Runs: runs, Blobs: kube.OpenBlobs(c, moduleNS), Registry: registry,
	}))
	return h
}

func TestTheChannelsModuleStartsAloneAndRefusesAnUnknownOp(t *testing.T) {
	h := composed(t)
	_, err := modtest.Send[contract.AcknowledgeOp, contract.OpAcknowledged](h, channels.Name,
		contract.AcknowledgeOp{Adapter: "telegram", ID: "no-such-op"})
	var ce *cqrs.Error
	if !errors.As(err, &ce) || ce.Code != cqrs.CodeNotFound {
		t.Fatalf("an op the queue does not hold is not_found through the module: %v", err)
	}
}

func TestTheChannelsModuleAcceptsADuplicateCompletion(t *testing.T) {
	h := composed(t)
	for range 2 {
		if _, err := modtest.Send[contract.CompleteOp, contract.OpCompleted](h, channels.Name,
			contract.CompleteOp{ID: "never-enqueued"}); err != nil {
			t.Fatalf("a completion of an unknown or already-completed op is legal, at-least-once: %v", err)
		}
	}
}

func TestTheChannelsModuleReconcilesWhatIsGoneAsANoOp(t *testing.T) {
	h := composed(t)
	if _, err := modtest.Send[contract.ReconcileChannel, contract.ReconcileResult](h, channels.Name,
		contract.ReconcileChannel{Name: "gone", Namespace: moduleNS}); err != nil {
		t.Fatalf("a Channel that no longer exists reconciles to nothing: %v", err)
	}
	if _, err := modtest.Send[contract.ReconcileChannelAdapter, contract.ReconcileResult](h, channels.Name,
		contract.ReconcileChannelAdapter{Name: "gone", Namespace: moduleNS}); err != nil {
		t.Fatalf("a ChannelAdapter that no longer exists reconciles to nothing: %v", err)
	}
}

func TestTheChannelsModuleFansOutNothingForAConversationThatIsGone(t *testing.T) {
	h := composed(t)
	_, err := modtest.Send[contract.FanOutThread, contract.ThreadFannedOut](h, channels.Name,
		contract.FanOutThread{Conversation: "gone"})
	if !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("a fan-out for an unknown conversation names the missing record: %v", err)
	}
}

func TestAnAbsentChannelsModuleRefuses(t *testing.T) {
	h := modtest.New(t) // nothing composed
	_, err := modtest.Send[contract.CompleteOp, contract.OpCompleted](h, channels.Name, contract.CompleteOp{ID: "o"})
	if !errors.Is(err, kernel.ErrModuleAbsent) {
		t.Fatalf("a call to an absent module must refuse with ErrModuleAbsent, got %v", err)
	}
}

func TestTheChannelsModuleRefusesToComposeWithoutItsDependencies(t *testing.T) {
	if _, err := channels.Entry(channels.Deps{})(modtest.New(t).Env()); err == nil {
		t.Fatal("an entry missing its client, reader, queue and state must fail at composition, not at the first call")
	}
}
