// Package batch is the conversations module's use cases over a SELECTION of
// named conversations: close, delete, mark read and mark unread.
//
// Each is a FAN-OUT of the one-conversation command, deliberately and not a
// manager-side batch verb: a second implementation of ending a conversation
// would be free to drift from the first. The walk is sequential and never
// aborts, because a batch that stops on its first bad row is a batch nobody can
// reason about. A batch carries NAMES and a flag and nothing else: no filter, no
// query, no "everything matching", so a mis-set filter can never act on more
// than one screen of conversations, and every decision is read from cached state.
package batch

import (
	"context"
	"errors"
	"log"
	"strconv"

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

// Summaries projects a conversation as the list does, for a reader.
type Summaries interface {
	Summary(obj *kernel.Object, reader string) contract.Summary
}

// Handler runs the batches.
type Handler struct {
	cluster   Cluster
	channels  Channels
	summaries Summaries
	commander contract.Commander
}

// New builds the handler.
func New(cluster Cluster, channels Channels, summaries Summaries, commander contract.Commander) *Handler {
	return &Handler{cluster: cluster, channels: channels, summaries: summaries, commander: commander}
}

// Outcome is a batch's per-name results and totals.
type Outcome struct {
	Results []contract.Result
	Totals  map[string]int
}

func newOutcome(capacity int) *Outcome {
	return &Outcome{Results: make([]contract.Result, 0, capacity), Totals: map[string]int{}}
}

func (o *Outcome) add(r contract.Result) {
	o.Results = append(o.Results, r)
	o.Totals[r.Outcome]++
}

// checkNames validates a selection. The cap is the list page size, enforced HERE
// and not only in the selection UI: the blast radius must equal one screen of
// conversations whatever the client sends.
func checkNames(names []string, article string) *contract.Refusal {
	if len(names) == 0 {
		return &contract.Refusal{Kind: contract.RefusedInvalid, Message: "names is required"}
	}
	if len(names) > contract.PageSize {
		return &contract.Refusal{
			Kind:    contract.RefusedInvalid,
			Message: article + " batch is limited to " + strconv.Itoa(contract.PageSize) + " conversations",
		}
	}
	return nil
}

func result(name, outcome, reason string) contract.Result {
	return contract.Result{Name: name, Outcome: outcome, Reason: reason}
}

// act sends one command and folds its failure into a result.
func (h *Handler) act(ctx context.Context, action, name, actor, logAction, failed string) (contract.Result, bool) { //nolint:revive // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	if err := h.commander.Act(ctx, action, name, actor); err != nil {
		if errors.Is(err, contract.ErrNoCommandCredential) {
			return result(name, contract.OutcomeSkipped, domain.NoCommandReason), false
		}
		log.Printf("%s %s: %v", logAction, name, err)
		return result(name, contract.OutcomeFailed, failed), false
	}
	log.Printf("console write: action=%s identity=%s conversation=%s", logAction, actor, name)
	return contract.Result{}, true
}

// Close ends each named conversation through the command surface, the same
// command, code path, archiving and teardown a person typing it gets.
// includeWorking is the opt-in that abandons in-progress runs: the only thing the
// caller decides, since a phase asserted by the browser is stale by definition.
func (h *Handler) Close(ctx context.Context, names []string, includeWorking bool, actor string) (*Outcome, *contract.Refusal) {
	if ref := checkNames(names, "a close"); ref != nil {
		return nil, ref
	}
	out := newOutcome(len(names))
	for _, name := range names {
		out.add(h.closeOne(ctx, name, includeWorking, actor))
	}
	return out, nil
}

func (h *Handler) closeOne(ctx context.Context, name string, includeWorking bool, actor string) contract.Result {
	obj := h.cluster.Get(kernel.KindConversations, name)
	if obj == nil {
		return result(name, contract.OutcomeFailed, "no such conversation — it may already have been closed")
	}
	if reason, refused := domain.CloseRefusal(obj, includeWorking); refused {
		return result(name, contract.OutcomeSkipped, reason)
	}
	if _, ok := domain.ThreadFor(obj, h.channels.Primary()); !ok {
		return result(name, contract.OutcomeSkipped, domain.NotJoinedReason)
	}
	if res, ok := h.act(ctx, contract.ActionClose, name, actor, "bulk-close", "closing failed"); !ok {
		return res
	}
	return result(name, contract.OutcomeClosed, "")
}

// Delete reclaims each named CLOSED conversation. What it does NOT mirror from
// close is implicitness: a name not already Closed is SKIPPED with "close it
// first", never closed on the way through.
func (h *Handler) Delete(ctx context.Context, names []string, actor string) (*Outcome, *contract.Refusal) {
	if ref := checkNames(names, "a delete"); ref != nil {
		return nil, ref
	}
	out := newOutcome(len(names))
	for _, name := range names {
		out.add(h.deleteOne(ctx, name, actor))
	}
	return out, nil
}

func (h *Handler) deleteOne(ctx context.Context, name, actor string) contract.Result {
	obj := h.cluster.Get(kernel.KindConversations, name)
	if obj == nil {
		return result(name, contract.OutcomeFailed, "no such conversation — it may already have been deleted")
	}
	if reason, refused := domain.DeleteRefusal(obj); refused {
		return result(name, contract.OutcomeSkipped, reason)
	}
	// The primary channel rather than a live thread: a closed conversation's
	// thread is archived and may be gone, so requiring a binding would refuse
	// every conversation this verb exists for.
	if h.channels.Primary() == "" {
		return result(name, contract.OutcomeSkipped, domain.NotJoinedReason)
	}
	if res, ok := h.act(ctx, contract.ActionDelete, name, actor, "bulk-delete", "deleting failed"); !ok {
		return res
	}
	return result(name, contract.OutcomeDeleted, "")
}

// MarkRead marks the named conversations' console threads read for the reader.
// The watermark of each is read off the conversation's own cached state, so the
// browser cannot report having seen activity it never rendered; the manager
// clamps and enforces monotonicity on top.
func (h *Handler) MarkRead(ctx context.Context, names []string, actor, reader string) (*Outcome, *contract.Refusal) {
	if ref := checkNames(names, "a read"); ref != nil {
		return nil, ref
	}
	out := newOutcome(len(names))
	var marks []contract.ReadMark
	for _, name := range names {
		obj := h.cluster.Get(kernel.KindConversations, name)
		if obj == nil {
			out.add(result(name, contract.OutcomeFailed, domain.NoSuchConversation))
			continue
		}
		marks = append(marks, contract.ReadMark{Conversation: name, ReadAt: domain.ReadReportTime(h.summaries.Summary(obj, reader))})
	}
	h.submit(ctx, out, marks, actor, reader, "mark read", "marking read failed")
	return out, nil
}

// MarkUnread rewinds the named conversations' watermark for the ACTING reader
// alone. With no resolved reader there is no per-person watermark to rewind, and
// rewinding the CHANNEL-WIDE one would un-read the thread for every other reader
// too, so the whole request is refused rather than degrading to that.
func (h *Handler) MarkUnread(ctx context.Context, names []string, actor, reader string) (*Outcome, *contract.Refusal) {
	if ref := checkNames(names, "an unread"); ref != nil {
		return nil, ref
	}
	if reader == "" {
		return nil, &contract.Refusal{
			Kind: contract.RefusedConflict, Message: "this console has no reader salt projected, so there is no per-person mark to rewind",
		}
	}
	out := newOutcome(len(names))
	var marks []contract.ReadMark
	for _, name := range names {
		obj := h.cluster.Get(kernel.KindConversations, name)
		if obj == nil {
			out.add(result(name, contract.OutcomeFailed, domain.NoSuchConversation))
			continue
		}
		at, ok := domain.RewindTarget(h.summaries.Summary(obj, reader))
		if !ok {
			out.add(result(name, contract.OutcomeSkipped, "nothing on this console thread has to be read yet"))
			continue
		}
		marks = append(marks, contract.ReadMark{Conversation: name, ReadAt: at, Rewind: true})
	}
	h.submit(ctx, out, marks, actor, reader, "mark unread", "marking unread failed")
	return out, nil
}

// submit hands the marks to the manager. A conversation the console merely
// OBSERVES, or one with nothing to have been read, is skipped rather than sent;
// a failed submission is folded into every mark's result under failReason.
func (h *Handler) submit(ctx context.Context, out *Outcome, marks []contract.ReadMark, actor, reader, logAction, failReason string) { //nolint:revive // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	channel := h.channels.Primary()
	var send []contract.ReadMark
	for _, m := range marks {
		obj := h.cluster.Get(kernel.KindConversations, m.Conversation)
		if _, ok := domain.ThreadFor(obj, channel); !ok {
			out.add(result(m.Conversation, contract.OutcomeSkipped, domain.NotJoinedReason))
			continue
		}
		if m.ReadAt == "" {
			out.add(result(m.Conversation, contract.OutcomeSkipped, "this conversation has no activity to have been read"))
			continue
		}
		m.Channel, m.Reader = channel, reader
		send = append(send, m)
	}
	if len(send) == 0 {
		return
	}
	outcomes, err := h.commander.MarkRead(ctx, actor, send)
	if err != nil {
		reason := failReason
		if errors.Is(err, contract.ErrNoCommandCredential) {
			reason = domain.NoCommandReason
		}
		log.Printf("%s: %v", logAction, err)
		for _, m := range send {
			out.add(result(m.Conversation, contract.OutcomeFailed, reason))
		}
		return
	}
	for _, o := range outcomes {
		out.add(result(o.Conversation, o.Outcome, o.Reason))
	}
}
