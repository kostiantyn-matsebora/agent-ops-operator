// Package lifecycle is the conversations module's use cases on ONE conversation:
// bring a closed one back, and drop a stored context. Both are manager verbs the
// console CALLS; it still performs no Kubernetes write.
//
// Reopen is per-row on purpose: a bulk reopen would re-materialise threads
// across every bound channel at once, announcing itself on surfaces nobody is
// watching.
package lifecycle

import (
	"context"
	"errors"
	"log"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/domain"
)

// Cluster is the read of the cached objects.
type Cluster interface {
	Get(kind, name string) *kernel.Object
}

// Channels is the read of the console channel.
type Channels interface {
	Primary() string
}

// Handler runs the single-conversation verbs.
type Handler struct {
	cluster   Cluster
	channels  Channels
	commander contract.Commander
}

// New builds the handler.
func New(cluster Cluster, channels Channels, commander contract.Commander) *Handler {
	return &Handler{cluster: cluster, channels: channels, commander: commander}
}

// Reopen brings one closed conversation back.
func (h *Handler) Reopen(ctx context.Context, name, actor string) *contract.Refusal {
	obj := h.cluster.Get(kernel.KindConversations, name)
	if obj == nil {
		return &contract.Refusal{Kind: contract.RefusedNotFound, Message: domain.NoSuchConversation}
	}
	if !domain.IsPhase(obj, domain.PhaseClosed) {
		phase := kernel.ConversationView(obj).Status.Phase
		return &contract.Refusal{
			Kind:    contract.RefusedConflict,
			Message: "only a closed conversation can be reopened; this one is " + strings.ToLower(phase),
		}
	}
	if h.channels.Primary() == "" {
		return &contract.Refusal{Kind: contract.RefusedForbidden, Message: domain.NotJoinedReason}
	}
	return h.act(ctx, contract.ActionReopen, name, actor)
}

// ResetContext drops a conversation's stored context. There is no joined check:
// a context reset names no channel at all, and the command layer's reach is the
// credential alone.
func (h *Handler) ResetContext(ctx context.Context, name, actor string) *contract.Refusal {
	if h.cluster.Get(kernel.KindConversations, name) == nil {
		return &contract.Refusal{Kind: contract.RefusedNotFound, Message: domain.NoSuchConversation}
	}
	return h.act(ctx, contract.ActionResetContext, name, actor)
}

// act sends the verb. The manager refuses one it cannot perform and NAMES why (a
// wiring that is gone, no context ever promised, already running); that is passed
// through rather than flattened, because "failed" sends nobody anywhere.
func (h *Handler) act(ctx context.Context, action, name, actor string) *contract.Refusal {
	if err := h.commander.Act(ctx, action, name, actor); err != nil {
		if errors.Is(err, contract.ErrNoCommandCredential) {
			return &contract.Refusal{Kind: contract.RefusedUnavailable, Message: domain.NoCommandReason}
		}
		return &contract.Refusal{Kind: contract.RefusedConflict, Message: err.Error()}
	}
	log.Printf("console write: action=%s identity=%s conversation=%s", action, actor, name)
	return nil
}
