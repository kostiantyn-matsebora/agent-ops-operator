package integration

import (
	"context"
	"errors"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/peers"
)

// peerBridges registers what the signals module asks of the modules around
// it, beyond the wiring module's claimant queries (wiringQueries): the conversation and chat code cmd/manager registers for the
// conversations and channels contracts. A test of the module is then a test
// of the real routing.
type peerBridges struct {
	Reader        client.Reader
	Client        client.Client
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	Inputs        *inputqueue.Queue
	Activity      *activity.Log
	Runtime       runtimepod.Config
	MaxQueued     int
	Router        *convhandler.Router
	Ops           *channelshandler.OpQueue
	Bus           command.Transport
	Scheme        *runtime.Scheme
	Registry      *channelshandler.Registry
}

// register composes the channels and runtimes modules, with the originator and
// the router's answers, on the processors. The wiring module is on queries
// already.
func (b peerBridges) register(commands *command.Processor, queries *query.Processor, control string) {
	nss := kernel.Namespaces{Control: control, Conversations: control}
	ops := b.Ops
	if ops == nil {
		ops = &channelshandler.OpQueue{Conversations: b.Conversations, Runs: b.Runs, Registry: channelshandler.NewRegistry(), Transport: memory.Open()}
	}
	cl := b.Client
	if cl == nil {
		cl, _ = b.Reader.(client.Client)
	}
	if err := peers.Install(module.Env{Commands: commands, Queries: queries, Bus: b.Bus}, peers.Config{
		Reader: b.Reader, Client: cl, Namespaces: nss, Ops: ops, Conversations: b.Conversations, Runs: b.Runs, Blobs: b.Blobs,
		Inputs: b.Inputs, Runtime: b.Runtime, Scheme: b.Scheme, Registry: b.Registry, SkipWiring: true,
	}); err != nil {
		panic(err)
	}
	p := convhandler.Peers{Commands: commands, Queries: queries}
	originator := &convhandler.Originator{Deps: convhandler.Deps{
		Conversations: b.Conversations, Runs: b.Runs, Blobs: b.Blobs, Inputs: b.Inputs, Reader: b.Reader,
		Namespace: control, Activity: b.Activity, Peers: p, MaxQueued: b.MaxQueued,
	}}
	if b.Router != nil && b.Router.Peers.Commands == nil {
		b.Router.Peers = p
		if b.Ops != nil {
			b.Router.Ops = convhandler.NewOutbox(p)
		}
	}
	if err := errors.Join(
		query.Register(queries, originator.Backlog),
		command.RegisterWithContext(commands, originator.Originate),
		command.RegisterWithContext(commands, b.Router.Answer),
		command.RegisterWithContext(commands, b.Router.DeliverReply),
	); err != nil {
		panic(err)
	}
}

// serverPeers is peerBridges over the API server last built by apiServer().
func serverPeers() handler.Peers {
	s := lastServer
	maxQueued := s.MaxQueuedConversations
	if maxQueued <= 0 {
		maxQueued = 50
	}
	commands, queries := command.NewProcessor(nil), wiringQueries()
	peerBridges{
		Reader: k8sClient, Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: testInputs,
		Activity: s.Activity, Runtime: s.Runtime, MaxQueued: maxQueued, Router: s.Router, Ops: s.Ops,
	}.register(commands, queries, ns)
	return handler.Peers{Commands: commands, Queries: queries}
}

// sourceShim, adapterShim and consumerShim give a module handler the
// controller-runtime Reconcile signature the suite's tests drive, so a test
// reads as it always did: build the reconciler, hand it a request.
type sourceShim struct{ *handler.Sources }

func (s sourceShim) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := s.Sources.Reconcile(ctx, contract.ReconcileSignalSource{Namespace: req.Namespace, Name: req.Name})
	return ctrl.Result{RequeueAfter: res.RequeueAfter}, err
}

type adapterShim struct{ *handler.Adapters }

func (s adapterShim) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := s.Adapters.Reconcile(ctx, contract.ReconcileSignalAdapter{Namespace: req.Namespace, Name: req.Name})
	return ctrl.Result{RequeueAfter: res.RequeueAfter}, err
}

type consumerShim struct{ *handler.Consumer }

func (s consumerShim) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, err := s.Consumer.Reconcile(ctx, contract.ReconcileSignal{Namespace: req.Namespace, Name: req.Name})
	return ctrl.Result{RequeueAfter: res.RequeueAfter}, err
}

// signalSourceReconciler is the SignalSource handler over the suite's stores.
func signalSourceReconciler() sourceShim {
	return sourceShim{&handler.Sources{
		Client: k8sClient, Signals: signalCollections.Signals, Cooldowns: signalCollections.Cooldowns,
		Receipts: signalCollections.Receipts, Peers: serverPeers(), Checks: wiring.SchemaChecks(),
	}}
}
