package handler

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// ConditionTopicReady reports the outcome of the latest ensure-topic op.
const ConditionTopicReady = "TopicReady"

// Op is one outbound operation addressed to a channel implementation.
// Delivery is at-least-once; consumers must tolerate duplicates by ID.
//
// The payload is STRUCTURED, never rendered: `Message` says what is being
// communicated and `Topic` describes the thread to create. The adapter turns
// either into whatever its surface speaks. See message.go for why.
type Op struct {
	ID           string `json:"id"`
	Channel      string `json:"channel"`
	Conversation string `json:"conversation,omitempty"`
	// ConversationID is the owning conversation's own system identity
	// (its ID, carried BESIDE Conversation, the display name) — opaque,
	// never a name, never a correlation key (conversation-identity). Empty
	// on an op with no owning conversation at all (a general-surface
	// notice); never empty for a real conversation, since ID is
	// backend-minted at create.
	ConversationID string `json:"conversationId,omitempty"`
	// CorrelationID is the owning conversation's own spec.correlationId —
	// the sender-minted correlation id, carried BESIDE ConversationID
	// (channel-adapter-contract OPS-9). Additive and opaque: a conformant
	// adapter ignores it exactly as it ignores any field it does not
	// recognise. Empty on a conversation that predates the field (legacy —
	// never synthesized), on a chat-originated conversation, and on an op
	// with no owning conversation at all.
	CorrelationID string        `json:"correlationId,omitempty"`
	Kind          domain.OpKind `json:"kind"`
	ThreadID      *string       `json:"threadId,omitempty"` // send target; nil = general

	// Topic describes the thread to create (ensure-topic only).
	Topic *domain.TopicDescriptor `json:"topic,omitempty"`
	// Message is the semantic message to post (send only).
	Message *domain.Message `json:"message,omitempty"`

	channelType string
	enqueuedAt  time.Time
	claimedAt   time.Time // zero = queued
	// stable marks an op whose id is DERIVED from CR state, so reconciliation
	// re-enqueues it on every pass — a stable op is submitted to the bus as
	// command.KindOutStable (or KindOutDeleteConversation), which is what
	// makes a repeat enqueue dedup server-side while it is still pending,
	// retrying, parked or settled within the window (design D-4). Ephemeral
	// sends (acks, notices) carry a fresh id each time, are submitted as
	// command.KindOutEphemeral, and are never suppressed — saying the same
	// thing twice is correct when a user asked twice.
	stable bool
}

// Age reports how long an op has been outstanding since it was enqueued.
func (o *Op) Age() time.Duration { return time.Since(o.enqueuedAt) }

// ClaimedAt is the moment an adapter took the op (zero while still queued).
func (o *Op) ClaimedAt() time.Time { return o.claimedAt }

// ChannelType is the adapter this op is addressed to.
func (o *Op) ChannelType() string { return o.channelType }

// ReclaimAfter is the lease every adapter is told to expect on GET
// /channel/ops (server.go's claimedOp.ReclaimAfterSeconds) — a dead
// adapter's claim is returned to the queue after this long. Answering it is
// now the command bus's own job (design D-2's lease, D-10: "this becomes
// unnecessary once the bus's own lease-lapse-and-redelivery does it server-
// side") rather than OpQueue scanning for stale claims itself; the constant
// stays, unchanged, purely as the adapter-facing hint server.go already
// sends — commandbus/memory's own defaultLeaseDuration is kept equal to it
// on purpose, and a production nats bus is configured the same way (task
// 8's chart wiring).
const ReclaimAfter = 5 * time.Minute

// settledWindowSize bounds Settled's local mirror, matching the old in-
// memory queue's own "recent" ring — a settled id older than the last 512
// is simply no longer answerable as "settled", exactly as before.
const settledWindowSize = 512

// outKinds is every command.Kind the "out" family declares (design D-5) —
// Stats() asks the bus about each in turn, since the bus has no single call
// answering "every kind of this queue at once".
func outKinds() []command.Kind {
	return []command.Kind{command.KindOutStable, command.KindOutEphemeral, command.KindOutTopic, command.KindOutDeleteConversation}
}

// OpQueue is the channel-adapter-facing outbound surface: Enqueue* submits
// one task per op onto the command bus's "out.<channel>" queue family
// (design D-5), Claim/Complete are GET /channel/ops and POST /channel/ops/
// {id}/done's thin, direct wrappers over Transport.Claim/Settle/Fail, and
// Pending/Settled/Stats read a local mirror rather than the bus itself
// (design D-10) — the exact public surface this type carried before the
// command bus existed, kept byte-for-byte so the router, the reconciler and
// httpapi's handlers need no change at all.
//
// Every op's id is its command.CommandID verbatim: InputOpID/RunReplyOpID
// are the two shapes the channel-adapter contract actually PUBLISHES
// (ADA-15, MGR-6.2) and must therefore keep byte-for-byte; CloseTopicOpID and
// DeleteConversationOpID are producer/consumer-internal only — ADA-15 binds
// every adapter to treat them as opaque — so they are free to carry whatever
// this package needs, same as always: the bus never sees or interprets any
// of them beyond comparing for equality.
//
// `delete-conversation` is the one exception to every other op being
// DERIVED from CR state — see OpDeleteConversation's own doc comment — and
// is why its queue declares a short TTL and no park cool-off (design D-5):
// the finalizer's own grace period, not this op's retry count, is what
// gives up.
type OpQueue struct {
	// Conversations holds the conversations the queue marks delivery, archiving
	// and threads on as ops complete. Nil marks nothing.
	Conversations state.Collection[state.ConversationRecord]
	// Runs holds the conversations' append-only run history, for the run-reply
	// delivery marker (markDelivered) and its backstop.
	Runs     state.Appended[state.ConversationRecord, state.Run]
	Registry *Registry
	// Activity records enqueue and completion hops. Nil is inert.
	Activity *activity.Log

	// Transport is every Enqueue*/Claim/Complete call's own backend (async-command-
	// bus task 6). Required: a nil Transport fails the first real call it reaches,
	// exactly as every other command-bus-backed surface in this module does
	// (internal/httpapi's own accept handlers) — cmd/manager wires the same
	// Transport value here that every other producer and consumer in the process
	// shares.
	Transport command.Transport
	// ChannelsFor lists the names of every Channel whose spec.adapter names the
	// adapter. Optional: a replica that restarted knows no channel queue until
	// the feed or an enqueue shows it one, and this closes that window from the
	// Kubernetes cache. Nil leaves Claim to what it has learned.
	ChannelsFor func(ctx context.Context, adapter string) []string
	// Concurrency sizes the in-process consumer.Pool Run builds per
	// Registry-registered channel queue (design D-10's "in-process providers
	// become a consumer"). Defaults to 1 when zero or negative.
	Concurrency int
	// ReceiptAdapters names the adapters whose acknowledgement is their receipt
	// of the message from the manager, and nothing more (the console, which
	// pushes on to browsers fire-and-forget): the manager consumes the message
	// at the acknowledgement. Every other adapter (Telegram) reports done or
	// failed after delivering to its surface, within the delivery TTL that
	// starts at its acknowledgement (design D-17).
	ReceiptAdapters []string

	mu sync.Mutex
	// claimed indexes a currently-claimed op's PUBLISHED id (the id an
	// external adapter sees on GET /channel/ops and echoes back to POST
	// /channel/ops/{id}/done) onto the bus task it came from: the lease
	// token Complete must present to Settle/Fail, and the attempt/
	// maxAttempts pair Complete uses to tell a retry from a dead end without
	// a second round trip to the bus (resultingStateAfterFail).
	claimed map[string]claimEntry
	// pending/settled are the watch-fed local mirror design D-10 asks
	// Pending/Settled to read instead of the bus — updated synchronously by
	// every Submit/Claim/Settle/Fail THIS value makes (markFromState), and
	// kept current for transitions made elsewhere (another replica, the
	// bus's own reaping) by watchMirror's Feed consumption once Run is
	// running. Reconcile-hot-path cost is exactly what this trades away
	// (design.md's own Risks).
	//
	// pending clears on ANY final state (Succeeded, Dead, Expired). settled
	// is narrower — SUCCEEDED only, never Dead — and doubles as enqueue's
	// own local short-circuit: see markFromState's and enqueue's doc
	// comments for why a Dead task must never be mistaken for a settled one
	// here.
	pending     map[string]bool
	settled     map[string]bool
	settledRing []string
	// channelAdapter maps every out.<channel> queue this process has seen to
	// the adapter that serves it (Channel.spec.adapter), learned from its own
	// enqueues and from watchMirror's Feed consumption. Claim(adapter) drains
	// every channel queue of that adapter and Stats() reports per adapter, and
	// the bus has no "list every queue in use" call, so this is the one place
	// the channel->adapter fact lives (design D-10: one queue per Channel).
	channelAdapter map[string]string
	// poolWake nudges Run to start a consumer for a newly learned channel.
	poolWake chan struct{}
	// sendSeq numbers this queue's fire-and-forget sends. sendEpoch makes their
	// ids unique ACROSS manager restarts, not merely within one process:
	// adapters dedup by op id, as the contract tells them to, so a counter that
	// restarted at 1 handed a fresh notice the id of one already acknowledged —
	// and the adapter, correctly, refused to repeat it. Found by the
	// conformance suite's ack-once rule meeting the system pack's manager
	// restart.
	sendSeq   atomic.Int64
	sendEpoch string
}

// claimEntry is one externally-claimed op's bus-side credentials, keyed by
// its published id (see OpQueue.claimed).
type claimEntry struct {
	uid         string
	token       string
	attempt     int
	maxAttempts int
	op          *Op
}

func (q *OpQueue) init() {
	if q.claimed == nil {
		q.claimed = map[string]claimEntry{}
		q.pending = map[string]bool{}
		q.settled = map[string]bool{}
		q.channelAdapter = map[string]string{}
		q.poolWake = make(chan struct{}, 1)
		q.sendEpoch = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
}
