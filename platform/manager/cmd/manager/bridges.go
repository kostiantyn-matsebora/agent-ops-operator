package main

import (
	"errors"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signalroute"
)

// signalBridgeDeps is what the transitional bridges answer from: the existing
// conversation, routing and chat code, which the signals module reaches only
// through the contracts below.
type signalBridgeDeps struct {
	Reader        client.Reader
	Namespaces    kernel.Namespaces
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	Inputs        *inputqueue.Queue
	Activity      *activity.Log
	Runtime       runtimes.Config
	MaxQueued     int
	Router        *chat.Router
	Ops           *channels.OpQueue
}

// registerSignalBridges registers, on the shared processors, the parts of the
// conversations and channels contracts the signals module asks. They wrap the
// code that exists today and are replaced by the modules' own handlers when
// sections 7 (channels) and 10 (conversations) land. The wiring contract's
// claimant queries are the wiring module's own.
func registerSignalBridges(commands *command.Processor, queries *query.Processor, d signalBridgeDeps) error {
	originator := &signalroute.Originator{Deps: signalroute.Deps{
		Conversations: d.Conversations, Runs: d.Runs, Blobs: d.Blobs, Inputs: d.Inputs, Reader: d.Reader,
		Namespace: d.Namespaces.Control, Activity: d.Activity, Runtime: d.Runtime, MaxQueued: d.MaxQueued,
	}}
	bridge := &chat.SignalBridge{Reader: d.Reader, Namespace: d.Namespaces.Control, Router: d.Router, Ops: d.Ops}
	if err := errors.Join(
		command.RegisterWithContext(commands, originator.Originate),
		command.RegisterWithContext(commands, bridge.Notify),
		command.RegisterWithContext(commands, bridge.Answer),
		command.RegisterWithContext(commands, bridge.DeliverReply),
		query.Register(queries, originator.Backlog),
		query.Register(queries, bridge.ChannelExists),
		query.Register(queries, bridge.ChatText),
	); err != nil {
		return fmt.Errorf("register the transitional signal bridges: %w", err)
	}
	return nil
}

// registerCoordinationBridges registers, on the shared command processor, the
// conversations contract's member mechanics the coordination module asks: open a
// member, close a conversation, append an input. They wrap the conversation code
// that exists today and are replaced by the conversations module's own handlers
// when section 10 lands.
func registerCoordinationBridges(commands *command.Processor, router *chat.Router) error {
	bridge := &chat.CoordinationBridge{Router: router}
	if err := errors.Join(
		command.RegisterWithContext(commands, bridge.CreateMember),
		command.RegisterWithContext(commands, bridge.CloseConversation),
		command.RegisterWithContext(commands, bridge.AppendInput),
	); err != nil {
		return fmt.Errorf("register the transitional coordination bridges: %w", err)
	}
	return nil
}
