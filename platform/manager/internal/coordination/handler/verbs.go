// Package handler holds the coordination module's handlers: the coordinator
// verbs (`invoke`, the scoped `close`, `escalate`), the reads a coordinating
// agent makes of its own subtree, the caller's authentication and the
// Coordinator reconciler's pass. Each decision is a domain rule; what is here
// is the reading and writing around it.
//
// Another module is reached through its contract alone: a member is opened, a
// conversation closed and an input appended by conversations/contract commands
// sent on the shared processor.
package handler

import (
	"context"
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Tokens derives the bearer tokens a caller presents. The derivation belongs to
// the channels side, which also mints them into runtime pods; the module is
// handed it, never imports it.
type Tokens struct {
	// Coordinator derives the per-conversation `coordinator:<name>:<conversation>`
	// token of a coordinated conversation's runtime pod.
	Coordinator func(coordinator, conversation string) string
	// ChannelReader derives a Channel's reader token.
	ChannelReader func(channel string) string
}

// Verbs serves the coordinator verbs, the reads and the authentication. It
// holds no per-request state.
type Verbs struct {
	// Reader reads the Coordinator and Channel CRs, uncached.
	Reader client.Reader
	// Namespace is the control namespace the wiring CRs live in.
	Namespace string
	// Conversations holds the conversations whose budget, escalation and
	// provenance the verbs read and write.
	Conversations state.Collection[state.ConversationRecord]
	// Inputs is the conversations' input queue, read to tell a member with an
	// input waiting from an idle one.
	Inputs *inputqueue.Queue
	// Activity records the hops the topology draws. Nil is inert.
	Activity *activity.Log
	// Commands reaches the conversations module's contract: open a member,
	// close a conversation, append an input.
	Commands *command.Processor
	// MasterToken derives every caller token; empty refuses every caller.
	MasterToken string
	Tokens      Tokens
}

// conversation reads one conversation by name, fresh.
func (v *Verbs) conversation(ctx context.Context, name string) (*state.ConversationRecord, error) {
	conv, _, err := v.Conversations.Get(ctx, state.Key(name))
	if err != nil {
		return nil, err
	}
	return &conv, nil
}

func (v *Verbs) coordinator(ctx context.Context, name string) (*agentopsv1alpha1.Coordinator, error) {
	var co agentopsv1alpha1.Coordinator
	if err := v.Reader.Get(ctx, types.NamespacedName{Namespace: v.Namespace, Name: name}, &co); err != nil {
		return nil, fmt.Errorf("read coordinator %s: %w", name, err)
	}
	return &co, nil
}

// lookupLink is the domain's Lookup over the store: by ID, never by name.
func (v *Verbs) lookupLink(ctx context.Context) domain.Lookup {
	return func(id string) (domain.Link, error) {
		rec, err := state.ConversationByID(ctx, v.Conversations, id)
		if err != nil {
			return domain.Link{}, err
		}
		return linkOf(rec), nil
	}
}

// ancestry walks causedBy from conv to the uncaused root.
func (v *Verbs) ancestry(ctx context.Context, conv *state.ConversationRecord) ([]domain.Link, error) {
	return domain.Ancestry(linkOf(conv), v.lookupLink(ctx))
}

// resolveActing is the Coordinator-owner resolution walk: which Coordinator the
// caller acts for.
func (v *Verbs) resolveActing(ctx context.Context, conv *state.ConversationRecord) (domain.Acting, error) {
	return domain.ResolveActing(linkOf(conv), func() ([]domain.Link, error) { return v.ancestry(ctx, conv) })
}

// refuse classifies a coordination refusal once, for the synchronous verbs and
// the reads, so the HTTP edge and a failed task cannot disagree about it. The
// detail is the refusal's own text; the cause stays reachable.
func refuse(err error) error {
	if err == nil {
		return nil
	}
	var coded *cqrs.Error
	if errors.As(err, &coded) {
		return err
	}
	return cqrs.Wrap(domain.CodeFor(err), err.Error(), err)
}

// codeForTask maps a refusal onto the closed vocabulary a failed task records:
// a conversation that is gone is not_found, a scope or token refusal forbidden
// and never worth retrying, anything else left to be retried as internal. The
// message stays the refusal's own text.
func codeForTask(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, state.ErrNotFound) {
		return consumer.WithCode(command.CodeNotFound, err)
	}
	switch domain.CodeFor(err) {
	case cqrs.CodeUnauthorized, cqrs.CodeForbidden:
		return consumer.WithCode(command.CodeForbidden, err)
	default:
		return err
	}
}

// closeConversation sends the conversations contract's close, with or without
// the subtree.
func (v *Verbs) closeConversation(ctx context.Context, name, reason string, cascade bool) error {
	_, err := command.SendWithContext[conversations.CloseConversation, conversations.ConversationClosed](
		v.Commands, ctx, conversations.CloseConversation{Name: name, Reason: reason, Cascade: cascade})
	return err
}

// appendInput sends the conversations contract's idempotent input append.
func (v *Verbs) appendInput(ctx context.Context, in conversations.AppendInput) error {
	_, err := command.SendWithContext[conversations.AppendInput, conversations.InputAppended](v.Commands, ctx, in)
	return err
}
