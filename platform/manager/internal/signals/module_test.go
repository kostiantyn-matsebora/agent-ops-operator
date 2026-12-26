package signals_test

import (
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/modtest"
)

const moduleNS = "agent-ops"

// composed is the signals module started alone over the memory bus, its
// collections over a fake cluster.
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
	ns := kernel.Namespaces{Control: moduleNS, Conversations: moduleNS}
	owned, _, err := signals.OpenKube(c, ns)
	if err != nil {
		t.Fatal(err)
	}
	h := modtest.New(t)
	h.Compose(signals.Name, signals.Entry(signals.Deps{
		Client: c, Reader: c, Scheme: scheme, Namespaces: ns, Collections: owned,
		Cooldowns: signals.NewCooldownBook(), Identity: "test-replica",
	}))
	return h
}

func TestTheSignalsModuleStartsAloneAndRefusesAnUnknownSource(t *testing.T) {
	h := composed(t)
	_, err := modtest.Send[contract.AcceptInbound, contract.Accepted](h, signals.Name, contract.AcceptInbound{
		Source:  "ghost",
		Signals: []contract.NormalizedSignal{{InitiationID: "i-1", Payload: "x"}},
	})
	var ce *cqrs.Error
	if !errors.As(err, &ce) || ce.Code != cqrs.CodeNotFound {
		t.Fatalf("an unknown source is not_found through the module: %v", err)
	}
}

func TestTheSignalsModuleReconcilesWhatIsGoneAsANoOp(t *testing.T) {
	h := composed(t)
	if _, err := modtest.Send[contract.ReconcileSignal, contract.ReconcileResult](h, signals.Name,
		contract.ReconcileSignal{Name: "gone", Namespace: moduleNS}); err != nil {
		t.Fatalf("a Signal that no longer exists reconciles to nothing: %v", err)
	}
	if _, err := modtest.Send[contract.ReconcileSignalAdapter, contract.ReconcileResult](h, signals.Name,
		contract.ReconcileSignalAdapter{Name: "gone", Namespace: moduleNS}); err != nil {
		t.Fatalf("a SignalAdapter that no longer exists reconciles to nothing: %v", err)
	}
}

func TestAnAbsentSignalsModuleRefuses(t *testing.T) {
	h := modtest.New(t) // nothing composed
	_, err := modtest.Send[contract.ReconcileSignal, contract.ReconcileResult](h, signals.Name,
		contract.ReconcileSignal{Name: "s", Namespace: moduleNS})
	if !errors.Is(err, kernel.ErrModuleAbsent) {
		t.Fatalf("a call to an absent module must refuse with ErrModuleAbsent, got %v", err)
	}
}

func TestTheSignalsModuleRefusesToComposeWithoutItsDependencies(t *testing.T) {
	if _, err := signals.Entry(signals.Deps{})(modtest.New(t).Env()); err == nil {
		t.Fatal("an entry missing its client, reader and collections must fail at composition, not at the first call")
	}
}
