// Package trigger holds the coordination module's edges: the Coordinator
// reconciler, which turns a watch event into a command carrying the object key,
// and the /coordinate/* HTTP binding, which authenticates a caller and turns a
// request into a contract command or query. No rule lives here (manager-modulith
// design D9).
package trigger

import (
	"context"
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
)

// Coordinator is the Coordinator reconciler's trigger.
type Coordinator struct {
	// Reader lists the coordinators a referenced kind's event maps back to.
	Reader client.Reader
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
}

// Reconcile sends the reconcile command for one Coordinator.
func (t *Coordinator) Reconcile(_ context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.Send[contract.ReconcileCoordinator, contract.ReconcileResult](t.Commands,
		contract.ReconcileCoordinator{Name: req.Name, Namespace: req.Namespace})
	return ctrl.Result{RequeueAfter: res.RequeueAfter}, err
}

// Start does nothing: a reconciler runs when the controller manager drives it
// (SetupWithManager), not on a loop of its own.
func (t *Coordinator) Start(context.Context) error { return nil }

// referencedKinds are the kinds a Coordinator's wiring can name. An event on any
// of them may change some Coordinator's Ready, so each is watched with the same
// requeue-all mapping. Table-driven rather than one fluent `.Watches()` call per
// kind, so registering one more referenced kind is a slice entry, not a repeated
// builder line.
var referencedKinds = []client.Object{ //nolint:gochecknoglobals // a read-only table of watched kinds, never mutated
	&agentopsv1alpha1.SignalSource{},
	&agentopsv1alpha1.Channel{},
	&agentopsv1alpha1.AgentProfile{},
	&agentopsv1alpha1.AgentRuntime{},
	&agentopsv1alpha1.MCPToolset{},
	&agentopsv1alpha1.MCPConfig{},
	&agentopsv1alpha1.AgentCapability{},
	&agentopsv1alpha1.Pipeline{},
}

// SetupWithManager wires the controller: coordinators, plus referenced-kind
// events mapped back to the coordinators naming them.
func (t *Coordinator) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("coordinator", "Coordinator")
	mapAny := handler.EnqueueRequestsFromMapFunc(reconcilers.RequeueAllIn(t.Reader, func() client.ObjectList {
		return &agentopsv1alpha1.CoordinatorList{}
	}))
	b := ctrl.NewControllerManagedBy(mgr).For(&agentopsv1alpha1.Coordinator{})
	for _, kind := range referencedKinds {
		b = b.Watches(kind, mapAny)
	}
	if err := b.Complete(t); err != nil {
		return fmt.Errorf("set up the coordinator controller: %w", err)
	}
	return nil
}
