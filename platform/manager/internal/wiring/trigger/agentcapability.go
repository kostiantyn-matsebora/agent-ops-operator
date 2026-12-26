package trigger

import (
	"context"
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/reconcilers"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// AgentCapability is the AgentCapability reconciler's trigger.
type AgentCapability struct {
	// Reader lists the capabilities a referenced kind's event maps back to.
	Reader client.Reader
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
}

// Reconcile sends the reconcile command for one AgentCapability.
func (t *AgentCapability) Reconcile(_ context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.Send[contract.ReconcileAgentCapability, contract.ReconcileResult](t.Commands,
		contract.ReconcileAgentCapability{Name: req.Name, Namespace: req.Namespace})
	return resultOf(res), err
}

// Start does nothing: a reconciler runs when the controller manager drives it
// (SetupWithManager), not on a loop of its own.
func (t *AgentCapability) Start(context.Context) error { return nil }

// SetupWithManager wires the controller: capabilities, plus referenced-kind
// events mapped back to the capabilities naming them.
func (t *AgentCapability) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("agentcapability", "AgentCapability")
	mapAny := handler.EnqueueRequestsFromMapFunc(reconcilers.RequeueAllIn(t.Reader, func() client.ObjectList {
		return &agentopsv1alpha1.AgentCapabilityList{}
	}))
	err := ctrl.NewControllerManagedBy(mgr).
		For(&agentopsv1alpha1.AgentCapability{}).
		Watches(&agentopsv1alpha1.AgentProfile{}, mapAny).
		Watches(&agentopsv1alpha1.AgentRuntime{}, mapAny).
		Watches(&agentopsv1alpha1.MCPToolset{}, mapAny).
		Watches(&agentopsv1alpha1.MCPConfig{}, mapAny).
		Complete(t)
	if err != nil {
		return fmt.Errorf("set up the agentcapability controller: %w", err)
	}
	return nil
}
