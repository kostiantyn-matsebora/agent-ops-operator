package handler

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// maxTraceAncestorHops bounds one causedBy walk — the same defensive bound
// state.Descendants puts on its own walk of a malformed graph. Ordinary
// coordination depth is tiny; reaching this means a cycle, not a deep tree.
const maxTraceAncestorHops = 1000

// TraceReach answers the trace stream's one question (runtime-trace design
// D5, the channel adapter specification's MGR-17): may THIS subscriber see
// THIS conversation's trace. It holds no state of its own — every answer is
// read fresh off the Channel CRs and the conversation record, so a member
// conversation caused after a subscriber connects is visible the moment its
// own run starts tracing, with nothing cached to go stale.
type TraceReach struct {
	// Reader lists the Channel CRs naming an adapter, uncached as every
	// other adapter-facing scope check in this package reads them.
	Reader client.Reader
	// Namespace is where those Channel CRs live (control).
	Namespace string
	// Conversations is read to walk a conversation's own ChannelRefs and its
	// CausedBy chain — the foundation-shared record every module reads
	// directly (invariants.md's two-doors rule).
	Conversations state.Collection[state.ConversationRecord]
}

// Subscriber is who is asking — a trace stream connection's own identity,
// the data clump stateAccess and adapter name would otherwise be, passed
// separately at every call (go.md: a data clump is a value object, and a
// bare bool deciding Allows' outcome is the control-flag anti-pattern
// otherwise).
type Subscriber struct {
	// Adapter is the ChannelAdapter CR name the connection authenticated as.
	Adapter string
	// StateAccess is the caller's own read of that CR's spec.stateAccess —
	// TraceReach holds no CR, so it never resolves this itself.
	StateAccess bool
}

// Allows reports whether sub may see conversationID's trace. A stateAccess
// subscriber sees every conversation (it can already read every one
// through /state/*); any other subscriber sees only a conversation bound to
// one of its own channels, or descended from one that is — a Coordinator
// member, at any depth, binds no channel of its own and is reached only
// through this walk.
func (t *TraceReach) Allows(ctx context.Context, sub Subscriber, conversationID string) bool {
	if sub.StateAccess {
		return true
	}
	if conversationID == "" {
		return false
	}
	served, err := t.servedChannels(ctx, sub.Adapter)
	if err != nil || len(served) == 0 {
		return false
	}
	return t.boundOrCaused(ctx, conversationID, served)
}

// servedChannels lists the Channel names bound to adapterName — the same
// "spec.adapter naming it" scan every other adapter-facing listing in this
// package already makes.
func (t *TraceReach) servedChannels(ctx context.Context, adapterName string) (map[string]bool, error) {
	var list agentopsv1alpha1.ChannelList
	if err := t.Reader.List(ctx, &list, client.InNamespace(t.Namespace)); err != nil {
		return nil, fmt.Errorf("list channels for adapter %s: %w", adapterName, err)
	}
	out := make(map[string]bool, len(list.Items))
	for i := range list.Items {
		if list.Items[i].Spec.Adapter == adapterName {
			out[list.Items[i].Name] = true
		}
	}
	return out, nil
}

// boundOrCaused walks conversationID's own CausedBy chain upward, bounded
// defensively against a malformed graph. A caused conversation binds no
// human channel of its own (coordination-loop), so the chain is what
// connects it to the root a channel is actually bound to.
func (t *TraceReach) boundOrCaused(ctx context.Context, conversationID string, served map[string]bool) bool {
	id := conversationID
	for hop := 0; hop < maxTraceAncestorHops; hop++ {
		conv, err := state.ConversationByID(ctx, t.Conversations, id)
		if err != nil {
			return false
		}
		if channelRefsIntersect(conv.ChannelRefs, served) {
			return true
		}
		if conv.CausedBy == nil || conv.CausedBy.Parent == "" {
			return false
		}
		id = conv.CausedBy.Parent
	}
	return false
}

// channelRefsIntersect reports whether any of refs names a served channel.
func channelRefsIntersect(refs []state.Ref, served map[string]bool) bool {
	for _, r := range refs {
		if served[r] {
			return true
		}
	}
	return false
}
