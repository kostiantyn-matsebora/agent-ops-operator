package integration

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring"
)

// channelShim and channelAdapterShim give the channels module's handlers the
// controller-runtime Reconcile signature the suite's tests drive, so a test
// reads as it always did: build the reconciler, hand it a request.
type channelShim struct{ *channelshandler.Channels }

func (s channelShim) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := s.Channels.Reconcile(ctx, contract.ReconcileChannel{Namespace: req.Namespace, Name: req.Name})
	return ctrl.Result{RequeueAfter: res.RequeueAfter}, err
}

type channelAdapterShim struct{ *channelshandler.Adapters }

func (s channelAdapterShim) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := s.Adapters.Reconcile(ctx, contract.ReconcileChannelAdapter{Namespace: req.Namespace, Name: req.Name})
	return ctrl.Result{RequeueAfter: res.RequeueAfter}, err
}

// channelReconciler is the Channel handler over the suite's cluster.
func channelReconciler(registry *channelshandler.Registry) channelShim {
	return channelShim{&channelshandler.Channels{Client: k8sClient, Registry: registry, Checks: wiring.SchemaChecks()}}
}
