package handler

import (
	"context"
	"crypto/subtle"

	"k8s.io/apimachinery/pkg/types"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// errUnauthenticated is what every authentication failure answers: a name naming
// nothing, a record that is going away and a wrong token all fail identically,
// so the caller learns nothing about which.
func errUnauthenticated() error {
	return &cqrs.Error{Code: cqrs.CodeUnauthorized, Detail: contract.ErrWrongToken.Error()}
}

// Authenticate resolves and authenticates the CALLING conversation: the caller
// declares its own ID (the runtime's CONVO_ID, which the chart's aops MCPConfig
// forwards as X-Aops-Conversation), and the manager re-derives
// `coordinator:<coordinator>:<name>` from the master key and compares it in
// constant time.
//
// ReachConversation names the Coordinator the conversation is the own root of.
// ReachActing resolves the Coordinator the caller ACTS FOR by walking causedBy to
// its uncaused root — so a plain member, the self-heal reaper included, which
// carries no coordinatorRef of its own, qualifies; a caller that resolves to none
// cannot be authenticated, there being no name to re-derive a token against.
func (v *Verbs) Authenticate(q contract.AuthenticateCaller) (contract.Caller, error) {
	ctx := context.Background()
	if v.MasterToken == "" || q.ConversationID == "" || q.Token == "" {
		return contract.Caller{}, errUnauthenticated()
	}
	conv, err := state.ConversationByID(ctx, v.Conversations, q.ConversationID)
	if err != nil || !conv.Live() {
		// A deletion-marked record is not a live match: a caller naming it fails
		// identically to a caller naming nothing at all.
		return contract.Caller{}, errUnauthenticated()
	}
	coordinator, err := v.coordinatorFor(ctx, conv, q.Reach)
	if err != nil {
		return contract.Caller{}, errUnauthenticated()
	}
	want := v.Tokens.Coordinator(coordinator, conv.Name)
	if subtle.ConstantTimeCompare([]byte(q.Token), []byte(want)) != 1 {
		return contract.Caller{}, errUnauthenticated()
	}
	return contract.Caller{Name: conv.Name}, nil
}

// coordinatorFor names the Coordinator a token is derived against for a reach.
func (v *Verbs) coordinatorFor(ctx context.Context, conv *state.ConversationRecord, reach string) (string, error) {
	if reach == contract.ReachActing {
		scope, err := v.resolveActing(ctx, conv)
		if err != nil {
			return "", err
		}
		if scope.Name == "" {
			return "", contract.ErrWrongToken
		}
		return scope.Name, nil
	}
	if conv.CoordinatorRef == "" {
		return "", contract.ErrWrongToken
	}
	return conv.CoordinatorRef, nil
}

// AuthenticateChannelReader authenticates a channel-reader token against the
// Channel it declares — the second reach class.
func (v *Verbs) AuthenticateChannelReader(q contract.AuthenticateChannelReader) (contract.ChannelReader, error) {
	if v.MasterToken == "" || q.Channel == "" || q.Token == "" {
		return contract.ChannelReader{}, errUnauthenticated()
	}
	var ch agentopsv1alpha1.Channel
	if err := v.Reader.Get(context.Background(), types.NamespacedName{Namespace: v.Namespace, Name: q.Channel}, &ch); err != nil {
		return contract.ChannelReader{}, errUnauthenticated()
	}
	want := v.Tokens.ChannelReader(ch.Name)
	if subtle.ConstantTimeCompare([]byte(q.Token), []byte(want)) != 1 {
		return contract.ChannelReader{}, errUnauthenticated()
	}
	return contract.ChannelReader{Name: ch.Name}, nil
}
