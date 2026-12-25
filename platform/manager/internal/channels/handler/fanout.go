package handler

import (
	"context"
	"slices"
	"sort"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"fmt"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// threadEntry is one owed line of a conversation's thread: its place in causal
// order (domain.Slot) and the record fact it carries.
type threadEntry struct {
	domain.Slot
	input *state.InputItem
	run   *state.Run
}

// fanOutTarget is one bound channel a thread entry may be delivered to.
type fanOutTarget struct {
	ref      string
	threadID string // empty: a binding with no topic yet, only a placeholder
	channel  *agentopsv1alpha1.Channel
}

// FanOutThread is THE ONE POINT that enqueues a thread entry (design D-15).
// Given the conversation record, its runs and its inputs, it enqueues every
// owed entry — each input, each tracked run's reply, the escalation digest and
// the reopen notice — to the queue of every bound channel, IN THE ORDER THEY
// HAPPENED: entries are sorted by their timestamp (input ReceivedAt, run
// FinishedAt, escalation time; the reopen notice opens the pass), with a run's
// reply before an input received no earlier than it finished. A queue keeps
// enqueue order and nothing more, so this is what keeps a thread reading in
// the order things happened — measured live, a nudge was once enqueued before
// the analysis it reacted to and reached the console first.
//
// It is called from the router the moment an input lands, from `/work/done`
// the moment a run is recorded, and from the reconciler on every pass as the
// BACKSTOP, which is why every rule below is idempotent:
//
//   - every op id is stable (per conversation, input or run, channel), so a
//     re-enqueue dedups against the bus's pending/settled window, and a run's
//     delivery marker on the record covers the window after a restart;
//   - an input is delivered to every bound channel EXCEPT the surface it was
//     typed on when that surface shows its own messages ("already seen" is a
//     fact about a SURFACE, never about a message), and an input that
//     predates provenance is delivered nowhere;
//   - a run's reply skips a channel already marked delivered (settling a stale
//     undelivered note), and a run written by a manager that did not track
//     delivery is skipped entirely — the caller backfills it;
//   - a binding with no thread yet is skipped, and a channel owed a run reply
//     it could not yet receive is reported in the result, so the reconcile
//     the thread triggers comes back for it.
//
// A COORDINATOR ROOT'S CHANNELS ARE BOUND AT CREATION, NOT AT ESCALATION
// (coordinator-unconditional-channels): every channel in `conv.ChannelRefs`
// already has a thread from the conversation's start, so nothing is fenced on
// `status.escalatedAt`.
//
// The result names every channel still owed a run reply (true), for the
// reconciler's DeliveryPending condition. A nil ops or an unbound conversation
// delivers nothing and owes nothing.
func FanOutThread(ctx context.Context, env Env, ops *OpQueue, conv *state.ConversationRecord, runs []state.Run) map[string]bool {
	owed := map[string]bool{}
	if ops == nil || len(conv.ChannelRefs) == 0 {
		return owed
	}
	f := &fanOut{
		pass: &deliveryPass{env: env, conv: conv, echoes: map[string]bool{}},
		ops:  ops, conv: conv, owed: owed,
		targets: boundTargets(ctx, env, conv),
	}
	for _, e := range orderedEntries(conv, runs, queuedInputs(ctx, env, conv)) {
		f.deliver(ctx, e)
	}
	return owed
}

// queuedInputs reads the inputs waiting on the conversation's input queue. A
// read that fails delivers none this pass: the reconcile re-derives the rest.
func queuedInputs(ctx context.Context, env Env, conv *state.ConversationRecord) []state.InputItem {
	waiting, err := env.Inputs.Waiting(ctx, conv.Name)
	if err != nil {
		log.FromContext(ctx).Error(err, "reading the inputs to fan out", "conversation", conv.Name)
		return nil
	}
	items := make([]state.InputItem, 0, len(waiting))
	for i := range waiting {
		items = append(items, waiting[i].Item)
	}
	return items
}

// boundTargets resolves every bound channel that has a thread binding, once
// per pass. A channel that is gone or names no adapter keeps its target with a
// nil channel: it owes a run reply nobody can receive, exactly as before.
func boundTargets(ctx context.Context, env Env, conv *state.ConversationRecord) []fanOutTarget {
	var targets []fanOutTarget
	for _, ref := range conv.ChannelRefs {
		binding := conv.Thread(ref)
		if binding == nil {
			continue
		}
		t := fanOutTarget{ref: ref, threadID: binding.ThreadID}
		if t.threadID != "" {
			var ch agentopsv1alpha1.Channel
			if err := env.Reader.Get(ctx, types.NamespacedName{Namespace: env.Namespace, Name: ref}, &ch); err == nil && ch.Spec.Adapter != "" {
				t.channel = &ch
			}
		}
		targets = append(targets, t)
	}
	return targets
}

// orderedEntries collects every entry the conversation may owe and sorts them
// causally. The sort is stable, so entries equal in both time and kind keep
// the order the record holds them in.
func orderedEntries(conv *state.ConversationRecord, runs []state.Run, queued []state.InputItem) []threadEntry {
	var entries []threadEntry
	if conv.Reopens > 0 {
		entries = append(entries, threadEntry{Slot: domain.Slot{Kind: domain.SlotReopenNotice}})
	}
	if conv.EscalatedAt != nil {
		entries = append(entries, threadEntry{Slot: domain.Slot{Kind: domain.SlotEscalation, At: *conv.EscalatedAt}})
	}
	for i := range runs {
		run := &runs[i]
		if !run.DeliveryTracked {
			continue
		}
		e := threadEntry{Slot: domain.Slot{Kind: domain.SlotRunReply}, run: run}
		if run.FinishedAt != nil {
			e.At = *run.FinishedAt
		} else {
			e.Undated = true
		}
		entries = append(entries, e)
	}
	inputs := append(slices.Clone(conv.Inputs), queued...)
	for i := range inputs {
		item := &inputs[i]
		if item.Origin == nil { // predates provenance: delivered nowhere
			continue
		}
		entries = append(entries, threadEntry{Slot: domain.Slot{Kind: domain.SlotInput, At: item.ReceivedAt}, input: item})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Before(entries[j].Slot) })
	return entries
}

// fanOut is the state one FanOutThread call carries.
type fanOut struct {
	pass    *deliveryPass
	ops     *OpQueue
	conv    *state.ConversationRecord
	owed    map[string]bool
	targets []fanOutTarget
}

// deliver enqueues one entry to every target that should show it.
func (f *fanOut) deliver(ctx context.Context, e threadEntry) {
	switch e.Kind {
	case domain.SlotReopenNotice:
		f.eachThread(func(ch *agentopsv1alpha1.Channel, tid *string) {
			f.ops.EnqueueReopenNotice(ctx, ch, f.conv, tid, domain.Notice(domain.ReopenNoticeText))
		})
	case domain.SlotEscalation:
		f.eachThread(func(ch *agentopsv1alpha1.Channel, tid *string) {
			f.ops.EnqueueEscalationMessage(ctx, ch, f.conv, tid, domain.Notice(f.conv.EscalationMessage))
		})
	case domain.SlotRunReply:
		f.deliverRunReply(ctx, e.run)
	case domain.SlotInput:
		f.deliverInput(ctx, e.input)
	}
}

// eachThread runs fn for every target that has a thread and a serving channel.
func (f *fanOut) eachThread(fn func(ch *agentopsv1alpha1.Channel, tid *string)) {
	for i := range f.targets {
		t := &f.targets[i]
		if t.channel == nil {
			continue
		}
		fn(t.channel, &t.threadID)
	}
}

// deliverRunReply enqueues one tracked run's reply to every bound thread that
// has not received it, and records in owed each channel still owing it.
func (f *fanOut) deliverRunReply(ctx context.Context, run *state.Run) {
	msg := RunReplyMessage(run)
	for i := range f.targets {
		t := &f.targets[i]
		if run.DeliveredTo(t.ref) {
			// A crash between markDelivered's run write and its note write
			// leaves the note naming a delivered run; this is the only pass
			// that visits it.
			if f.pass.env.Conversations != nil {
				SettleDeliveredNote(ctx, f.pass.env.Conversations, f.conv, t.ref, run.RunID)
			}
			continue
		}
		f.owed[t.ref] = true
		// A binding carrying no ThreadID yet is a dispatch in flight, not a
		// topic. EnqueueRunReply would still accept the empty id and the
		// adapter would park the reply on a channel-level pseudo-thread,
		// marking it delivered there PERMANENTLY — the real thread created
		// moments later would never receive the answer the person is waiting
		// for. Leaving it owed is what brings the reconcile back once the
		// thread exists.
		if t.threadID == "" || t.channel == nil {
			continue
		}
		f.ops.EnqueueRunReply(ctx, ThreadTarget{Channel: t.channel, ThreadID: &t.threadID}, f.conv, run.RunID, msg)
	}
}

// deliverInput enqueues one input to every bound thread but the surface that
// displayed it.
func (f *fanOut) deliverInput(ctx context.Context, item *state.InputItem) {
	msg, surface, echoes := f.pass.inputMessage(ctx, item)
	f.eachThread(func(ch *agentopsv1alpha1.Channel, tid *string) {
		if item.DeliverTo(ch.Name, surface, echoes) {
			f.ops.EnqueueInputDelivery(ctx, ThreadTarget{Channel: ch, ThreadID: tid}, f.conv, item.ID, msg)
		}
	})
}

// SettleDeliveredNote clears a thread's undelivered-reply note when it names
// the run that is recorded delivered there. markDelivered writes the run marker
// and then the note as two writes, and a crash between them leaves the note
// naming a reply that did arrive; both delivery passes (the fan-out and the
// reconciler backstop) call this for a run they skip as delivered. A note
// naming a DIFFERENT run is left alone: that reply is genuinely owed. Best
// effort: the note is observable bookkeeping, never what decides whether a
// reply is owed.
func SettleDeliveredNote(ctx context.Context, conversations state.Collection[state.ConversationRecord], conv *state.ConversationRecord, channel, runID string) {
	if b := conv.Thread(channel); b == nil || b.UndeliveredReply != runID {
		return
	}
	_ = clearUndeliveredNote(ctx, conversations, state.Key(conv.Name), channel, runID)
}

// FanOut is FanOutThread as a command handler, for a caller that holds a
// conversation's name rather than its record: it reads the record and its runs,
// then calls the one function every producer shares. It adds no enqueue path of
// its own.
type FanOut struct {
	Env           Env
	Ops           *OpQueue
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
}

// Handle fans out the named conversation's thread. A run list that cannot be
// read delivers the entries that need none; the reconcile re-derives the rest.
func (h *FanOut) Handle(ctx context.Context, c contract.FanOutThread) (contract.ThreadFannedOut, error) {
	conv, _, err := h.Conversations.Get(ctx, state.Key(c.Conversation))
	if err != nil {
		return contract.ThreadFannedOut{}, fmt.Errorf("read conversation %q to fan out its thread: %w", c.Conversation, err)
	}
	runs, _ := h.Runs.List(ctx, state.Key(c.Conversation))
	owed := FanOutThread(ctx, h.Env, h.Ops, &conv, runs)
	out := contract.ThreadFannedOut{}
	for ch := range owed {
		out.Owed = append(out.Owed, ch)
	}
	sort.Strings(out.Owed)
	return out, nil
}
