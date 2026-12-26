package handler

import (
	"errors"
	"testing"

	convhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/peers"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// composePeers stands up, over a fake cluster, the modules the signals module
// asks — answered by the very code cmd/manager registers for them today: the
// wiring module's claimant queries, and the conversation and chat code behind
// the conversations and channels contracts. A test of the handler is then a
// test of what it makes of their answers.
func composePeers(t *testing.T, c client.Client, stores state.Stores, acts *activity.Log, ops *channelshandler.OpQueue) (Peers, *inputqueue.Queue) {
	t.Helper()
	commands := command.NewProcessor(nil)
	queries := query.NewProcessor()

	inputs := &inputqueue.Queue{Bus: memory.Open(), Conversations: stores.Conversations}
	peers.Register(t, module.Env{Commands: commands, Queries: queries}, peers.Config{
		Reader: c, Client: c, Namespaces: kernel.Namespaces{Control: sigNS, Conversations: sigNS}, Ops: ops,
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: inputs,
	})
	originator := &convhandler.Originator{Deps: convhandler.Deps{
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: inputs, Reader: c,
		Namespace: sigNS, Activity: acts, MaxQueued: 50,
		Peers: convhandler.Peers{Commands: commands, Queries: queries},
	}}
	if err := errors.Join(
		query.Register(queries, originator.Backlog),
		command.RegisterWithContext(commands, originator.Originate),
	); err != nil {
		t.Fatal(err)
	}
	return Peers{Commands: commands, Queries: queries}, inputs
}
