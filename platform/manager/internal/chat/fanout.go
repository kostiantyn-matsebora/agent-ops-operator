package chat

import (
	"context"
	"sort"
	"time"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// reopenNoticeText is what a reopened conversation says on every bound thread.
const reopenNoticeText = "↩️ Conversation reopened — this thread is live again, with everything above it intact. " +
	"Reply here to continue."

// entryKind names what a thread entry is. The order of the constants is the
// tiebreak between entries stamped the same instant: a reopen opens the
// stretch, an escalation precedes the reply of the run it happened in, and a
// run's reply precedes an input received no earlier than it finished.
type entryKind int

const (
	entryReopenNotice entryKind = iota
	entryEscalation
	entryRunReply
	entryInput
)

// threadEntry is one owed line of a conversation's thread.
type threadEntry struct {
	kind entryKind
	// at is when it happened. undated entries (a run with no recorded finish)
	// sort after everything that has a time, which is where the reconciler
	// backstop always delivered them.
	at      time.Time
	undated bool
	input   *state.InputItem
	run     *state.Run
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
	for _, e := range orderedEntries(ctx, env, conv, runs) {
		f.deliver(ctx, e)
	}
	return owed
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
func orderedEntries(ctx context.Context, env Env, conv *state.ConversationRecord, runs []state.Run) []threadEntry {
	var entries []threadEntry
	if conv.Reopens > 0 {
		entries = append(entries, threadEntry{kind: entryReopenNotice})
	}
	if conv.EscalatedAt != nil {
		entries = append(entries, threadEntry{kind: entryEscalation, at: *conv.EscalatedAt})
	}
	entries = append(entries, runReplyEntries(runs)...)

	seenInput := make(map[string]bool, len(conv.Inputs)) //nolint:staticcheck // sized against the legacy record read below, release N's own dual read (D11)
	entries = append(entries, recordedInputEntries(conv, seenInput)...)
	entries = append(entries, queuedInputEntries(ctx, env, conv, seenInput)...)
	if e, ok := inflightInputEntry(ctx, env, conv, seenInput); ok {
		entries = append(entries, e)
	}

	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.undated != b.undated {
			return b.undated
		}
		if !a.at.Equal(b.at) {
			return a.at.Before(b.at)
		}
		return a.kind < b.kind
	})
	return entries
}

// runReplyEntries is orderedEntries' own first source: one entry per run
// whose reply is tracked for delivery, dated by its finish (undated while
// still running, sorted last by orderedEntries' own comparator).
func runReplyEntries(runs []state.Run) []threadEntry {
	entries := make([]threadEntry, 0, len(runs))
	for i := range runs {
		run := &runs[i]
		if !run.DeliveryTracked {
			continue
		}
		e := threadEntry{kind: entryRunReply, run: run}
		if run.FinishedAt != nil {
			e.at = *run.FinishedAt
		} else {
			e.undated = true
		}
		entries = append(entries, e)
	}
	return entries
}

// recordedInputEntries reads the legacy conv.Inputs record (predating this
// migration's bus queue) — release N's own dual read (design D11): nothing
// writes conv.Inputs any more, but an entry can still sit there, either
// from before the upgrade or from an old replica mid-rollout, until
// internal/controller.LegacyInputSweeper's own timer migrates it onto the
// queue and clears it. Without this, such an entry would wait on that
// sweep (and the next reconcile pass) before fanning out at all, rather
// than being lost — but reading it here keeps the delay at zero. It marks
// every entry it emits in seenInput, so queuedInputEntries and
// inflightInputEntry never double-deliver one a dual-write already
// recorded here. Removed in N+1, with the field.
func recordedInputEntries(conv *state.ConversationRecord, seenInput map[string]bool) []threadEntry {
	entries := make([]threadEntry, 0, len(conv.Inputs)) //nolint:staticcheck // the legacy record, read here as release N's own dual read (D11)
	for i := range conv.Inputs {
		item := &conv.Inputs[i]
		if item.Origin == nil { // predates provenance: delivered nowhere
			continue
		}
		seenInput[item.ID] = true
		entries = append(entries, threadEntry{kind: entryInput, at: item.ReceivedAt, input: item})
	}
	return entries
}

// queuedInputEntries reads bus-queued inputs (design
// conversation-inputs-on-convoy-queues): the one writer now submits here
// instead of conv.Inputs, so relay delivery must read the queue too, or a
// reply never reaches any OTHER bound channel. convinput.Waiting only ever
// surfaces a key's still-unclaimed HEAD, which is exactly the one input a
// fast-path call right after its own submit needs — a second input queued
// behind it is relayed by ITS OWN submit's own fast-path call in turn.
func queuedInputEntries(ctx context.Context, env Env, conv *state.ConversationRecord, seenInput map[string]bool) []threadEntry {
	queued, _ := convinput.Waiting(ctx, env.Bus, conv.Name)
	entries := make([]threadEntry, 0, len(queued))
	for i := range queued {
		item := &queued[i]
		if item.Origin == nil || seenInput[item.ID] {
			continue
		}
		entries = append(entries, threadEntry{kind: entryInput, at: item.ReceivedAt, input: item})
	}
	return entries
}

// inflightInputEntry resolves the currently-claimed input (design
// conversation-inputs-on-convoy-queues D4's own Inflight.TaskUID) by its own
// uid. It is Running, not Queued, so Waiting's Peek (above) never offers it —
// a channel that binds its topic WHILE a run is already in flight would
// otherwise never see the very input that opened the conversation. ok is
// false when there is no claim, the claim's task cannot be read, or the input
// was already seen through another path (seenInput).
func inflightInputEntry(ctx context.Context, env Env, conv *state.ConversationRecord, seenInput map[string]bool) (threadEntry, bool) {
	if env.Bus == nil || conv.Inflight == nil || conv.Inflight.TaskUID == "" {
		return threadEntry{}, false
	}
	task, err := env.Bus.GetTask(ctx, conv.Inflight.TaskUID)
	if err != nil {
		return threadEntry{}, false
	}
	payload, err := convinput.Decode(task.Payload)
	if err != nil {
		return threadEntry{}, false
	}
	item := payload.Item
	if item.Origin == nil || seenInput[item.ID] {
		return threadEntry{}, false
	}
	return threadEntry{kind: entryInput, at: item.ReceivedAt, input: &item}, true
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
	switch e.kind {
	case entryReopenNotice:
		f.eachThread(func(ch *agentopsv1alpha1.Channel, tid *string) {
			f.ops.EnqueueReopenNotice(ctx, ch, f.conv, tid, Notice(reopenNoticeText))
		})
	case entryEscalation:
		f.eachThread(func(ch *agentopsv1alpha1.Channel, tid *string) {
			f.ops.EnqueueEscalationMessage(ctx, ch, f.conv, tid, Notice(f.conv.EscalationMessage))
		})
	case entryRunReply:
		f.deliverRunReply(ctx, e.run)
	case entryInput:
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
		f.ops.EnqueueRunReply(ctx, t.channel, f.conv, run.RunID, &t.threadID, msg)
	}
}

// deliverInput enqueues one input to every bound thread but the surface that
// displayed it.
func (f *fanOut) deliverInput(ctx context.Context, item *state.InputItem) {
	msg, surface, echoes := f.pass.inputMessage(ctx, item)
	f.eachThread(func(ch *agentopsv1alpha1.Channel, tid *string) {
		if item.DeliverTo(ch.Name, surface, echoes) {
			f.ops.EnqueueInputDelivery(ctx, ch, f.conv, item.ID, tid, msg)
		}
	})
}
