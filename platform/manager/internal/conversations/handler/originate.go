// Package signalroute is the conversation-side half of routing a signal: given
// ONE admitted signal and ONE claimant, it reuses an open conversation the
// claimant originated for the signal's initiationId or opens one, and queues
// the message on it (Originator). The decisions BEFORE that — admission,
// cooldown, claims, the receipt — belong to the signals module (internal/
// signals); what remains here is the conversations module's own, kept in
// place until section 10 of manager-modulith moves it into
// internal/conversations.
//
// Everything here is idempotent against the state store: a pass repeated after
// a crash between the create and the status write finds what it made.
package handler

import (
	"context"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain"

	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"

	"sigs.k8s.io/controller-runtime/pkg/client"

	conversationscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Deps bundles what a pass needs from its caller.
type Deps struct {
	// Conversations holds every conversation: the reusable-conversation
	// lookup, the backlog count and conversation create. Read straight from
	// its source of truth, never a cache: a pass interrupted after a create
	// must find what it just made.
	Conversations state.Collection[state.ConversationRecord]
	// Runs holds the conversations' append-only run history, read to tell
	// whether a signal's message already reached its conversation.
	Runs state.Appended[state.ConversationRecord, state.Run]
	// Blobs holds a queued input's out-of-line payload.
	Blobs state.Blobs
	// Inputs is the conversations' input queue a signal's message is submitted
	// to. Nil is the legacy-only originator, which appends to the record's own
	// inputs (removed with the legacy dispatch, task 4.1).
	Inputs *inputqueue.Queue
	// Reader serves the reads a pass needs (claimants, capability and
	// runtime). The API server directly in production.
	Reader client.Reader
	// Namespace every object above lives in.
	Namespace string
	// Activity records the conversation hops. A nil log is inert.
	Activity *activity.Log
	// Peers reaches the modules around: wiring's addressing, runtimes' snapshot.
	Peers Peers
	// MaxQueued bounds the pending-conversation backlog a NEW conversation
	// may be created against.
	MaxQueued int
}

// Originator answers the conversations module's contract for the signals
// module, over the existing conversation code. It is the transitional
// implementation cmd/manager registers until the conversations module owns it.
type Originator struct {
	Deps Deps
}

// Originate routes one signal to one claimant: reuse an open conversation it
// already originated whose correlationId equals the signal's initiationId, or
// create one — unless the pending backlog is full, which refuses — then append
// the message.
func (o *Originator) Originate(ctx context.Context, c conversationscontract.Originate) (conversationscontract.OriginateResult, error) {
	claimant, err := claimants.ClaimantByKind(ctx, o.Deps.Reader, o.Deps.Namespace, chatKind(c.Claimant.Kind), c.Claimant.Name)
	if err != nil {
		return conversationscontract.OriginateResult{}, err
	}
	if claimant == nil {
		return conversationscontract.OriginateResult{}, &claimantGoneError{kind: c.Claimant.Kind, name: c.Claimant.Name}
	}
	name, outcome, err := routeOneClaimant(ctx, o.Deps, claimant, &c.Signal)
	if err != nil {
		return conversationscontract.OriginateResult{}, err
	}
	return conversationscontract.OriginateResult{Outcome: outcome, Conversation: name}, nil
}

// Backlog answers whether the pending backlog is full.
func (o *Originator) Backlog(_ conversationscontract.BacklogQuery) (conversationscontract.Backlog, error) {
	full, err := BacklogFull(context.Background(), o.Deps.Conversations, o.Deps.MaxQueued)
	return conversationscontract.Backlog{Full: full}, err
}

type claimantGoneError struct{ kind, name string }

func (e *claimantGoneError) Error() string {
	return "claimant " + e.kind + "/" + e.name + " no longer exists"
}

func chatKind(kind string) claimants.ClaimantKind {
	if kind == conversationscontract.ClaimantCoordinator {
		return claimants.ClaimantCoordinator
	}
	return claimants.ClaimantPipeline
}

// AddressedTarget parses a chat signal's payload for the `/<name> <task>`
// form. ok is false for any other text — including a command that only
// answers (the listing, /close, /exit, a bare /<name>), which /signal/inbound
// answers in place and never stores.
func AddressedTarget(ctx context.Context, peers Peers, sig *conversationscontract.OriginatingSignal) (name, task string, ok bool) {
	if sig.Kind != domain.KindChat {
		return "", "", false
	}
	cmd := peers.ParseAddressing(ctx, strings.TrimSpace(sig.Payload))
	if !cmd.Parsed || channelscontract.AnswersInPlace(cmd.Pipeline, cmd.Rest) {
		return "", "", false
	}
	return cmd.Pipeline, cmd.Rest, true
}

// BacklogFull reports whether the pending backlog has reached its bound.
// Only PENDING conversations count: an admitted one holds a pod (or is about
// to) and is already bounded by MAX_ACTIVE_CONVERSATIONS.
func BacklogFull(ctx context.Context, conversations state.Collection[state.ConversationRecord], maxQueued int) (bool, error) {
	pending, err := conversations.List(ctx, state.ByPhase, state.PhasePending)
	if err != nil {
		return false, err
	}
	return len(pending) >= maxQueued, nil
}
