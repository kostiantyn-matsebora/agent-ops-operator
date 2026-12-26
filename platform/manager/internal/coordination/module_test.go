package coordination_test

import (
	"context"
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/modtest"
)

const moduleNS = "agent-ops"

func deps(t *testing.T) coordination.Deps {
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
	return coordination.Deps{
		Client: c, Reader: c, Namespaces: kernel.Namespaces{Control: moduleNS, Conversations: moduleNS},
		Conversations: conversations,
		WorkspaceLayout: func(context.Context, client.Reader, string, agentopsv1alpha1.AgentCapabilitySpec) (string, string, bool) {
			return "", "", false
		},
		CapabilityRefs: func(context.Context, client.Reader, string, agentopsv1alpha1.AgentCapabilitySpec) []string {
			return nil
		},
		WorkspaceClaim: func(string, *agentopsv1alpha1.PipelinePersistence) string { return "" },
		MasterToken:    "master",
		Tokens: coordination.Tokens{
			Coordinator:   func(co, conv string) string { return "coordinator:" + co + ":" + conv },
			ChannelReader: func(ch string) string { return "channel:" + ch },
		},
	}
}

func composed(t *testing.T) *modtest.Host {
	t.Helper()
	h := modtest.New(t)
	h.Compose(coordination.Name, coordination.Entry(deps(t)))
	return h
}

func TestTheCoordinationModuleStartsAloneAndRefusesAnUnknownCaller(t *testing.T) {
	h := composed(t)
	_, err := modtest.Ask[contract.AuthenticateCaller, contract.Caller](h, coordination.Name,
		contract.AuthenticateCaller{ConversationID: "no-such", Token: "t", Reach: contract.ReachConversation})
	var ce *cqrs.Error
	if !errors.As(err, &ce) || ce.Code != cqrs.CodeUnauthorized {
		t.Fatalf("a caller naming nothing is unauthorized through the module: %v", err)
	}
}

func TestTheCoordinationModuleReconcilesWhatIsGoneAsANoOp(t *testing.T) {
	h := composed(t)
	if _, err := modtest.Send[contract.ReconcileCoordinator, contract.ReconcileResult](h, coordination.Name,
		contract.ReconcileCoordinator{Name: "gone", Namespace: moduleNS}); err != nil {
		t.Fatalf("a Coordinator that no longer exists reconciles to nothing: %v", err)
	}
}

func TestAnAbsentCoordinationModuleRefuses(t *testing.T) {
	h := modtest.New(t) // nothing composed
	_, err := modtest.Send[contract.StampMove, contract.MoveStamped](h, coordination.Name, contract.StampMove{Conversation: "c"})
	if !errors.Is(err, kernel.ErrModuleAbsent) {
		t.Fatalf("a call to an absent module must refuse with ErrModuleAbsent, got %v", err)
	}
}

func TestTheCoordinationModuleRefusesToComposeWithoutItsDependencies(t *testing.T) {
	if _, err := coordination.Entry(coordination.Deps{})(modtest.New(t).Env()); err == nil {
		t.Fatal("an entry missing its client, state and rules must fail at composition, not at the first call")
	}
}
