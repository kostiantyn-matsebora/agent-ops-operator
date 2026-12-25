package handler

import (
	"errors"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signalroute"
	wiringhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/handler"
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
	claimants := &wiringhandler.Claimants{Reader: c, Control: sigNS}
	originator := &signalroute.Originator{Deps: signalroute.Deps{
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs, Inputs: inputs, Reader: c,
		Namespace: sigNS, Activity: acts, MaxQueued: 50,
	}}
	bridge := &chat.SignalBridge{Reader: c, Namespace: sigNS, Ops: ops}
	if err := errors.Join(
		query.Register(queries, claimants.ForSource),
		query.Register(queries, claimants.One),
		query.Register(queries, originator.Backlog),
		query.Register(queries, bridge.ChannelExists),
		query.Register(queries, bridge.ChatText),
		command.RegisterWithContext(commands, originator.Originate),
		command.RegisterWithContext(commands, bridge.Notify),
	); err != nil {
		t.Fatal(err)
	}
	return Peers{Commands: commands, Queries: queries}, inputs
}
