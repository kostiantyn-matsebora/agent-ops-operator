// Package handler is the signals module's orchestration: it runs the rules of
// signals/domain over the module's own store and, for everything another
// module owns, asks that module through its contract — never its internals
// (manager-modulith design D4, D9). The reconcilers' triggers send it a
// command, and it answers.
package handler

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	channels "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
	wiring "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// Peers is how the module reaches the modules around it: the shared command
// and query processors, and the contracts they answer. It is the only place
// the handler names another module, and it names its contract alone.
type Peers struct {
	Commands *command.Processor
	Queries  *query.Processor
}

func ask[Q, D any](ctx context.Context, p *query.Processor, q Q) (D, error) {
	resp, err := query.ExecuteWithContext[Q, D](p, ctx, q)
	if err != nil {
		var zero D
		return zero, fmt.Errorf("ask %T: %w", q, err)
	}
	return resp.Data, nil
}

func send[C, R any](ctx context.Context, p *command.Processor, c C) (R, error) {
	r, err := command.SendWithContext[C, R](p, ctx, c)
	if err != nil {
		var zero R
		return zero, fmt.Errorf("send %T: %w", c, err)
	}
	return r, nil
}

// ClaimantsOf lists the Ready claimants of a source.
func (p Peers) ClaimantsOf(ctx context.Context, source string) ([]wiring.Claimant, error) {
	out, err := ask[wiring.ResolveClaimants, wiring.Claimants](ctx, p.Queries, wiring.ResolveClaimants{Source: source})
	return out.Items, err
}

// Claimant reads one claimant, by name alone (an addressed name) or by kind
// and name. Nil means it does not exist.
func (p Peers) Claimant(ctx context.Context, kind, name string) (*wiring.Claimant, error) {
	out, err := ask[wiring.ResolveClaimant, wiring.ResolvedClaimant](ctx, p.Queries, wiring.ResolveClaimant{Name: name, Kind: kind})
	if err != nil || !out.Found {
		return nil, err
	}
	return &out.Claimant, nil
}

// ChannelExists reports whether the Channel exists. A module that cannot
// answer reads as "no": a chat signal naming a Channel nothing can confirm has
// nowhere to be answered.
func (p Peers) ChannelExists(ctx context.Context, name string) bool {
	out, err := ask[channels.ChannelQuery, channels.ChannelExists](ctx, p.Queries, channels.ChannelQuery{Name: name})
	if err != nil {
		log.FromContext(ctx).Info("could not read the channel of a chat signal", "channel", name, "error", err.Error())
		return false
	}
	return out.Exists
}

// ChatText reads how a chat payload parses.
func (p Peers) ChatText(ctx context.Context, text string) (channels.ChatText, error) {
	return ask[channels.ChatTextQuery, channels.ChatText](ctx, p.Queries, channels.ChatTextQuery{Text: text})
}

// BacklogFull reports whether the pending-conversation backlog is full.
func (p Peers) BacklogFull(ctx context.Context) (bool, error) {
	out, err := ask[conversations.BacklogQuery, conversations.Backlog](ctx, p.Queries, conversations.BacklogQuery{})
	return out.Full, err
}

// Notify posts a notice on a surface, fire-and-forget: a lost notice loses no
// fact, because the Signal records the Dropped reason.
func (p Peers) Notify(ctx context.Context, channel, inReplyTo string, n domain.Notice) {
	choices := make([]channels.Choice, 0, len(n.Choices))
	for _, c := range n.Choices {
		choices = append(choices, channels.Choice(c))
	}
	_, err := send[channels.Notify, channels.Notified](ctx, p.Commands, channels.Notify{
		Channel: channel, InReplyTo: inReplyTo, Text: n.Text, Choices: choices,
	})
	if err != nil {
		log.FromContext(ctx).Info("a notice could not be posted", "channel", channel, "error", err.Error())
	}
}

// Originate routes a signal to one claimant.
func (p Peers) Originate(ctx context.Context, sig conversations.OriginatingSignal, c wiring.Claimant) (conversations.OriginateResult, error) {
	return send[conversations.Originate, conversations.OriginateResult](ctx, p.Commands, conversations.Originate{
		Signal: sig, Claimant: conversations.Claimant{Kind: c.Kind, Name: c.Name},
	})
}

// Answer answers a chat command in place.
func (p Peers) Answer(ctx context.Context, a channels.AnswerCommand) (channels.Answered, error) {
	return send[channels.AnswerCommand, channels.Answered](ctx, p.Commands, a)
}

// Reply delivers an addressed reply to its conversation.
func (p Peers) Reply(ctx context.Context, r conversations.DeliverReply) (conversations.ReplyResult, error) {
	return send[conversations.DeliverReply, conversations.ReplyResult](ctx, p.Commands, r)
}
