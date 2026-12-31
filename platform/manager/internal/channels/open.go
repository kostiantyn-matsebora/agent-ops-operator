package channels

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// The op queue and its registry, re-exported for the composition root, which
// may import this package and nothing beneath it. One queue is shared by the
// module and by what still enqueues through it directly (origination and the
// conversation reconciler, until the conversations module owns them through
// FanOutThread).
type (
	// OpQueue is the channel-adapter-facing outbound surface: one queue per
	// Channel on the command bus's out.<channel> family.
	OpQueue = handler.OpQueue
	// Registry resolves in-process channel providers by adapter name.
	Registry = handler.Registry
)

// NewRegistry builds an empty provider registry.
func NewRegistry() *Registry { return handler.NewRegistry() }

// QueueDeps is what the op queue is built from.
type QueueDeps struct {
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Registry      *Registry
	Activity      *activity.Log
	// Transport is the one bus every producer and consumer in the process
	// shares.
	Transport command.Transport
	// Concurrency sizes the in-process consumer pool per registered channel
	// type. Zero or negative is one.
	Concurrency int
	// ReceiptAdapters names the adapters whose acknowledgement is only their
	// receipt of the message (the console).
	ReceiptAdapters []string
	// ChannelsFor lists the Channels an adapter serves, from the cache, so a
	// replica that has just restarted claims at once. Optional.
	ChannelsFor func(ctx context.Context, adapter string) []string
}

// NewQueue builds the op queue the module delivers through.
func NewQueue(d QueueDeps) *OpQueue {
	return &OpQueue{
		Conversations: d.Conversations, Runs: d.Runs, Registry: d.Registry, Activity: d.Activity,
		Transport: d.Transport, Concurrency: d.Concurrency, ReceiptAdapters: d.ReceiptAdapters,
		ChannelsFor: d.ChannelsFor,
	}
}

// DeriveSignalAdapterToken derives a SignalAdapter's contract token from the
// master key. The derivation is the channels module's — one place holds every
// adapter token's context — and the signals module is handed it.
func DeriveSignalAdapterToken(masterKey, adapterName string) string {
	return domain.DeriveSignalAdapterToken(masterKey, adapterName)
}

// DeriveCoordinatorToken derives the per-conversation token a coordinated
// conversation's runtime pod holds, from the master key. Held here beside every
// other token's context; the coordination module is handed it.
func DeriveCoordinatorToken(masterKey, coordinatorName, conversationName string) string {
	return domain.DeriveCoordinatorToken(masterKey, coordinatorName, conversationName)
}

// DeriveChannelReaderToken derives the token scoped to one Channel's reader
// reach, from the master key.
func DeriveChannelReaderToken(masterKey, channelName string) string {
	return domain.DeriveChannelReaderToken(masterKey, channelName)
}

// The op and queue-statistics types and the contract version the HTTP edge
// names, re-exported so the composition imports this package and nothing
// beneath it.
type (
	// Op is one outbound message or action queued for a channel adapter.
	Op = handler.Op
	// QueueStat is one channel queue's depth, as GET /status reports it.
	QueueStat = handler.QueueStat
)

// The channel adapter wire contract versions: the one served, and the one
// served beside it for the retired routes' grace release.
const (
	ContractVersion         = domain.ContractVersion
	PreviousContractVersion = domain.PreviousContractVersion
)

// DeriveAdapterToken derives a ChannelAdapter's contract token from the master
// key.
func DeriveAdapterToken(masterKey, adapterName string) string {
	return domain.DeriveAdapterToken(masterKey, adapterName)
}

// TraceReach answers GET /channel/trace/stream's one scope question (design
// D5, channel-adapter contract MGR-17), re-exported for the composition root.
type TraceReach = handler.TraceReach

// TraceSubscriber is who is asking TraceReach.Allows, re-exported for the
// composition root.
type TraceSubscriber = handler.Subscriber

// TraceReachDeps is what a TraceReach is built from.
type TraceReachDeps struct {
	// Reader lists the Channel CRs naming an adapter.
	Reader client.Reader
	// Namespace is where those Channel CRs live (control).
	Namespace string
	// Conversations is the foundation-shared conversation record, read
	// directly per invariants.md's two-doors rule.
	Conversations state.Collection[state.ConversationRecord]
}

// NewTraceReach builds the trace stream's scope check.
func NewTraceReach(d TraceReachDeps) *TraceReach {
	return &TraceReach{Reader: d.Reader, Namespace: d.Namespace, Conversations: d.Conversations}
}
