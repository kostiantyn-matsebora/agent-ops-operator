package chat

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// CoordinationBridge answers the conversations contract's member mechanics —
// open a member, close a conversation, append an input — for the coordination
// module, over the conversation code that exists today. It is the transitional
// half of conversations/contract and is replaced by the conversations module's
// own handlers when section 10 lands.
type CoordinationBridge struct {
	Router *Router
}

// CreateMember opens the member conversation for one `agents[]` entry. The
// coordination module already refused an unknown entry, a cycle and a spent
// budget; this re-reads the caller and the Coordinator it names and does the
// conversation's own part.
func (b *CoordinationBridge) CreateMember(ctx context.Context, c contract.CreateMember) (contract.MemberCreated, error) {
	r := b.Router
	caller, _, err := r.Conversations.Get(ctx, state.Key(c.Caller))
	if err != nil {
		return contract.MemberCreated{}, fmt.Errorf("read caller %s: %w", c.Caller, err)
	}
	var co agentopsv1alpha1.Coordinator
	if err = r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: c.Coordinator}, &co); err != nil {
		return contract.MemberCreated{}, fmt.Errorf("read coordinator %s: %w", c.Coordinator, err)
	}
	entry := co.AgentEntry(c.Entry)
	if entry == nil {
		return contract.MemberCreated{}, fmt.Errorf("coordinator/%s declares no agents[%s] entry", c.Coordinator, c.Entry)
	}
	member, err := r.createMember(ctx, &caller, entry, c.Task, c.InitiationID)
	if err != nil {
		return contract.MemberCreated{}, err
	}
	return contract.MemberCreated{Name: member.Name}, nil
}

// CloseConversation closes one conversation, with its subtree when asked. A
// conversation that is gone is already closed.
func (b *CoordinationBridge) CloseConversation(ctx context.Context, c contract.CloseConversation) (contract.ConversationClosed, error) {
	r := b.Router
	conv, _, err := r.Conversations.Get(ctx, state.Key(c.Name))
	if err != nil {
		return contract.ConversationClosed{}, state.IgnoreNotFound(err)
	}
	if c.Cascade {
		return contract.ConversationClosed{}, r.closeWithCascade(ctx, &conv, c.Reason)
	}
	return contract.ConversationClosed{}, r.closeConversationReason(ctx, &conv, c.Reason)
}

// AppendInput queues one member-attributed task input, once.
func (b *CoordinationBridge) AppendInput(ctx context.Context, c contract.AppendInput) (contract.InputAppended, error) {
	r := b.Router
	id := c.InputID
	if id == "" {
		id = newInputID()
	}
	item := state.InputItem{
		ID: id, Type: state.InputTask, Payload: c.Payload, ReceivedAt: time.Now(),
		Origin: &state.InputOrigin{Kind: state.OriginMember, Name: c.From, Entry: c.Entry},
	}
	if c.ConversationID != "" {
		return contract.InputAppended{}, r.appendInputIdempotentByID(ctx, c.ConversationID, item)
	}
	return contract.InputAppended{}, r.appendInputIdempotent(ctx, c.Conversation, item)
}
