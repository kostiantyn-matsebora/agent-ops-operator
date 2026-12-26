package handler

import (
	"context"
	"time"

	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// AppendManagerInput appends one input the MANAGER itself wrote to a named
// conversation, origin `{kind: manager, name: move-per-turn}` (design D-C),
// through the same idempotent append a member's result takes. It is a `reply`,
// not a `task`, because only a reply resumes the conversation's stored
// context (and degrades to a task when there is none): the corrective turn
// has to see what the agent concluded, or it answers from nothing.
// Same append: a Closed
// conversation receives nothing, a repeat of an id still pending is a no-op.
// Delivery to the conversation's bound threads is the reconciler's, by the
// existing per-destination rule — nothing here posts.
func (r *Router) AppendManagerInput(ctx context.Context, convName, inputID, payload string) error {
	item := state.InputItem{
		ID: inputID, Type: state.InputReply, Payload: payload, ReceivedAt: time.Now(),
		Origin: &state.InputOrigin{Kind: state.OriginManager, Name: channelscontract.MoveRuleName},
	}
	return r.appendInputIdempotent(ctx, convName, item)
}
