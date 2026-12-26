// Package trigger holds the wiring module's reconcilers. Each turns a watch
// event into a command carrying the object key and maps the answer to a
// requeue — no rule lives here (manager-modulith design D9).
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

// Pipeline is the Pipeline reconciler's trigger.
type Pipeline struct {
	// Reader lists the pipelines a referenced kind's event maps back to.
	Reader client.Reader
	// Commands is the shared processor Reconcile sends its command on.
	Commands *command.Processor
}

// Reconcile sends the reconcile command for one Pipeline.
func (t *Pipeline) Reconcile(_ context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := command.Send[contract.ReconcilePipeline, contract.ReconcileResult](t.Commands,
		contract.ReconcilePipeline{Name: req.Name, Namespace: req.Namespace})
	return resultOf(res), err
}

// Start does nothing: a reconciler runs when the controller manager drives it
// (SetupWithManager), not on a loop of its own.
func (t *Pipeline) Start(context.Context) error { return nil }

// SetupWithManager wires the controller: pipelines, plus referenced-kind
// events mapped back to the pipelines naming them. A pipeline no longer
// watches its SIBLINGS — that watch existed so a conflict could converge when
// the older claimant went away, and there are no conflicts left to converge.
func (t *Pipeline) SetupWithManager(mgr ctrl.Manager) error {
	reconcilers.Track("pipeline", "Pipeline")
	mapAny := handler.EnqueueRequestsFromMapFunc(reconcilers.RequeueAllIn(t.Reader, func() client.ObjectList {
		return &agentopsv1alpha1.PipelineList{}
	}))
	err := ctrl.NewControllerManagedBy(mgr).
		For(&agentopsv1alpha1.Pipeline{}).
		Watches(&agentopsv1alpha1.SignalSource{}, mapAny).
		Watches(&agentopsv1alpha1.Channel{}, mapAny).
		Watches(&agentopsv1alpha1.AgentProfile{}, mapAny).
		Watches(&agentopsv1alpha1.AgentRuntime{}, mapAny).
		Watches(&agentopsv1alpha1.MCPToolset{}, mapAny).
		Watches(&agentopsv1alpha1.MCPConfig{}, mapAny).
		Watches(&agentopsv1alpha1.AgentCapability{}, mapAny).
		Complete(t)
	if err != nil {
		return fmt.Errorf("set up the pipeline controller: %w", err)
	}
	return nil
}
