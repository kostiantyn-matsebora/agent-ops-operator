package integration

import (
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/peers"
)

// peerSetups remembers what each reconciler's peer modules were composed over,
// so a test that changes one setting (the context volume, drain awareness)
// recomposes them with the rest as they were.
var peerSetups sync.Map

// peerConfigFor is what the channels, runtimes and wiring modules are composed
// over for a reconciler's stores and namespaces.
func peerConfigFor(r *convhandler.ConversationReconciler, ops *channelshandler.OpQueue, rt runtimepod.Config) peers.Config {
	if ops == nil {
		ops = &channelshandler.OpQueue{Conversations: r.Conversations, Runs: r.Runs, Registry: channelshandler.NewRegistry(), Transport: memory.Open()}
	}
	return peers.Config{
		Reader: k8sClient, Client: k8sClient, Namespaces: r.Namespaces, Ops: ops,
		Conversations: r.Conversations, Runs: r.Runs, Blobs: r.Blobs, Inputs: r.Inputs, Runtime: rt,
	}
}

// wirePeers composes the peer modules a reconciler reaches over their contracts
// and points it at them. A nil ops is a manager with chat switched off: the
// reconciler enqueues nothing, though the modules still answer.
func wirePeers(r *convhandler.ConversationReconciler, ops *channelshandler.OpQueue, rt runtimepod.Config) *convhandler.ConversationReconciler {
	cfg := peerConfigFor(r, ops, rt)
	peerSetups.Store(r, cfg)
	applyPeers(r, cfg)
	if ops != nil {
		r.Ops = convhandler.NewOutbox(r.Peers)
	}
	return r
}

func applyPeers(r *convhandler.ConversationReconciler, cfg peers.Config) {
	cmds, queries := peers.Compose(cfg)
	r.Peers = convhandler.Peers{Commands: cmds, Queries: queries}
}

// repeer recomposes r's peer modules with one setting changed.
func repeer(r *convhandler.ConversationReconciler, change func(*peers.Config)) {
	v, _ := peerSetups.Load(r)
	cfg := v.(peers.Config)
	change(&cfg)
	peerSetups.Store(r, cfg)
	applyPeers(r, cfg)
	if r.Ops != nil {
		r.Ops = convhandler.NewOutbox(r.Peers)
	}
}

// wireRouterPeers does for a Router what wirePeers does for a reconciler.
func wireRouterPeers(rt *convhandler.Router, ops *channelshandler.OpQueue, rtc runtimepod.Config) *convhandler.Router {
	cmds, queries := peers.Compose(peers.Config{
		Reader: k8sClient, Client: k8sClient, Namespaces: rt.Namespaces, Ops: ops,
		Conversations: rt.Conversations, Runs: rt.Runs, Blobs: rt.Blobs, Inputs: rt.Inputs, Runtime: rtc,
	})
	rt.Peers = convhandler.Peers{Commands: cmds, Queries: queries}
	if ops != nil {
		rt.Ops = convhandler.NewOutbox(rt.Peers)
	}
	return rt
}
