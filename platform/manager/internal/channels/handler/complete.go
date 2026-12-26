package handler

import (
	"context"
	"fmt"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// Complete finishes an op. Unknown or already-completed ids are tolerated
// (at-least-once delivery makes duplicate completions legal) — handled here
// by claimed no longer holding an entry for id, so there is nothing left to
// Settle or Fail against.
//
// THE HANDLERS BELOW STILL RUN SYNCHRONOUSLY BEFORE THIS RETURNS (design
// D-10): finishEnsureTopic, markDelivered/markUndelivered, markThreadArchived.
// The thread binding they write is what inbound messages resolve through.
//
// 2026-08-13 INCIDENT, AND WHY THIS NO LONGER RELEASES A DEDUP ENTRY BY
// HAND. The OLD queue had no retry or backoff of its own, so the only way a
// failed stable op ever got another chance was Complete deleting its own
// completed-window entry on ANY transport failure — Telegram rate-limited a
// 44-alert burst, 74 rejected sends released themselves and got re-derived
// at once, and 22 topics stayed empty for four and a half hours with the
// answers already sitting delivered-nowhere in status.runs[].result.
//
// The command bus's own per-queue attempts and backoff (design D-5: 8
// attempts, 5s→5m jittered, for out.stable) is what replaces that hack now:
// a failed attempt calls Fail with the matching ErrorCode and lets the BUS
// retry it with backoff, rather than forcing an immediate release the way
// the old code did. A handler that fails — the Kubernetes write itself,
// not the adapter's own call — still "releases the id, as today" (design
// D-10): Fail(CodeInternal) puts the SAME task back into Retrying (or Dead,
// once attempts are exhausted), which is this surface's modern equivalent
// of the old hand-rolled release.
func (q *OpQueue) Complete(ctx context.Context, id string, res domain.OpResult) {
	entry, ok := q.takeClaim(ctx, id)
	if !ok {
		return
	}
	op := entry.op

	// The manager's own view of delivery. An adapter that also POSTs /activity
	// reports the latency it measured on the wire; this one is queue-to-ack.
	done := completedEvent(op, res)
	done.LatencyMs = time.Since(op.enqueuedAt).Milliseconds()
	q.Activity.Emit(done)

	handlerErr := q.runSideEffects(ctx, op, res)
	if code, detail := failureOf(res, handlerErr); code != "" {
		if err := q.Transport.Fail(ctx, entry.uid, entry.token, code, detail); err != nil {
			// The op stays leased and is redelivered when the lease lapses: say so.
			log.FromContext(ctx).Error(err, "record a failed channel op; it will be redelivered when its lease lapses", "op", id, "task", entry.uid)
			return
		}
		q.markFromState(id, domain.StateAfterFail(code, entry.attempt, entry.maxAttempts))
		return
	}
	if err := q.Transport.Settle(ctx, entry.uid, entry.token); err != nil {
		log.FromContext(ctx).Error(err, "acknowledge a channel op; it will be redelivered when its lease lapses", "op", id, "task", entry.uid)
		return
	}
	q.markFromState(id, command.StateSucceeded)
}

// takeClaim removes and returns the claim an acknowledgement left for id.
// False when there is none to settle: a duplicate completion, a lapsed lease.
func (q *OpQueue) takeClaim(ctx context.Context, id string) (claimEntry, bool) {
	q.mu.Lock()
	q.init()
	entry, ok := q.claimed[id]
	if ok {
		delete(q.claimed, id)
	}
	q.mu.Unlock()
	if ok {
		return entry, true
	}
	// The claim may have been made on another replica (the stream and the
	// acknowledgement are separate connections a Service can spread). The
	// bus holds the lease, so read it back before calling this a duplicate.
	entry, ok = q.adoptRunning(ctx, id)
	if !ok {
		return claimEntry{}, false
	}
	q.mu.Lock()
	delete(q.claimed, id)
	q.mu.Unlock()
	return entry, true
}

// failureOf decides how a completion is recorded on the bus: the error code and
// its detail, or "" when the op succeeded.
func failureOf(res domain.OpResult, handlerErr error) (command.ErrorCode, string) {
	switch {
	case res.Error != "":
		// An adapter's reported error maps to unavailable (design D-6), so a
		// rate-limited surface backs off rather than dead-lettering on its
		// first rejection.
		return command.CodeUnavailable, res.Error
	case handlerErr != nil:
		// The adapter's own call succeeded; the manager's OWN write failed.
		// Not covered by the adapter-error mapping above.
		return command.CodeInternal, handlerErr.Error()
	}
	return "", ""
}

// completedEvent is the manager's own view of one op's delivery: the adapter
// delivered to the CHANNEL (not the manager, which is no wiring node, so the
// served-by edge every reply travels would never light up). An adapter's error
// marks it failed.
func completedEvent(op *Op, res domain.OpResult) activity.Event {
	ev := activity.Event{
		Kind:         activity.KindChannelOpCompleted,
		From:         activity.Node(activity.NodeChannelAdapter, op.channelType),
		To:           activity.Node(activity.NodeChannel, op.Channel),
		Conversation: op.Conversation, OpID: op.ID, Code: string(op.Kind), Detail: op.Channel,
	}
	if res.Error != "" {
		ev.Status = activity.StatusError
		ev.Detail = op.Channel + ": " + res.Error
	}
	return ev
}

// runSideEffects runs the one Kubernetes-state-mutating handler op.Kind
// calls for, logging and returning its error so Complete (and the
// in-process handler) can decide Settle vs Fail — never deciding that
// itself. A nil return means "nothing more to do", not "this op
// succeeded": OpSend's run-reply failure branch and OpCloseTopic/
// OpDeleteConversation's own failure branches run a side effect (or just a
// log line) and still return nil, because Complete's own res.Error check
// already decided Fail before this runs at all.
func (q *OpQueue) runSideEffects(ctx context.Context, op *Op, res domain.OpResult) error {
	switch op.Kind {
	case domain.OpEnsureTopic:
		if err := q.finishEnsureTopic(ctx, op, res); err != nil {
			log.FromContext(ctx).Error(err, "complete ensure-topic", "conversation", op.Conversation)
			return err
		}
		return nil
	case domain.OpSend:
		return q.sendSideEffects(ctx, op, res)
	case domain.OpDeleteConversation:
		// The bus retries this per design D-5's own declared attempts; the
		// finalizer's grace, not this op's own state, is what eventually
		// gives up. There is no object left to mark against either way.
		if res.Error != "" {
			log.FromContext(ctx).Info("delete-conversation op failed; the thread was not told",
				"channel", op.Channel, "conversation", op.Conversation, "error", res.Error)
		}
		return nil
	case domain.OpCloseTopic:
		return q.closeTopicSideEffects(ctx, op, res)
	}
	logFailedOp(ctx, op, res)
	return nil
}

// sendSideEffects marks a run reply delivered, or undelivered, once the adapter
// has reported. Any other send has nothing to mark.
func (q *OpQueue) sendSideEffects(ctx context.Context, op *Op, res domain.OpResult) error {
	logger := log.FromContext(ctx)
	switch {
	case res.Error == "" && domain.IsRunReply(op.ID):
		// Delivery becomes a FACT on the conversation. Marking on completion
		// rather than on enqueue is what makes the two paths safe: an op lost
		// before completion is re-derived by reconciliation, and one completed
		// before a restart is not.
		if err := q.markDelivered(ctx, op); err != nil {
			logger.Error(err, "mark run reply delivered", "conversation", op.Conversation, "op", op.ID)
			return err
		}
	case domain.IsRunReply(op.ID):
		// Complete's own res.Error branch already decided to Fail this task —
		// this is purely the observable half: an owed reply is visible on the
		// object itself, not only in manager logs.
		if err := q.markUndelivered(ctx, op); err != nil {
			logger.Error(err, "mark run reply undelivered", "conversation", op.Conversation, "op", op.ID)
		}
		logger.Info("run reply send failed; will be retried or re-derived",
			"channel", op.Channel, "conversation", op.Conversation, "op", op.ID, "error", res.Error)
	default:
		logFailedOp(ctx, op, res)
	}
	return nil
}

// closeTopicSideEffects records the archive. Archiving became a FACT on the
// conversation when closing stopped deleting: the object survives the close, so
// there is something to record against.
func (q *OpQueue) closeTopicSideEffects(ctx context.Context, op *Op, res domain.OpResult) error {
	logger := log.FromContext(ctx)
	if res.Error != "" {
		logger.Info("close-topic op failed; leaving the thread open",
			"channel", op.Channel, "conversation", op.Conversation, "error", res.Error)
		return nil
	}
	if err := q.markThreadArchived(ctx, op); err != nil {
		logger.Error(err, "mark thread archived", "conversation", op.Conversation, "op", op.ID)
		return err
	}
	return nil
}

// logFailedOp NAMES THE OP. The incident the Complete doc comment describes was
// diagnosable only by correlating counts across two systems, because this line
// said neither which op nor which kind had failed.
func logFailedOp(ctx context.Context, op *Op, res domain.OpResult) {
	if res.Error == "" {
		return
	}
	log.FromContext(ctx).Info("channel op failed; will be retried or re-derived",
		"op", op.ID, "kind", string(op.Kind), "channel", op.Channel,
		"conversation", op.Conversation, "error", res.Error)
}

// markThreadArchived records that one bound thread has been archived, so
// reconciliation stops re-deriving its close-topic op. Mirrors markDelivered,
// including the conflict retry: a close races the next status write.
//
// A conversation on its way out is tolerated as NotFound — the finalizer path
// has no object to mark and does not need one.
func (q *OpQueue) markThreadArchived(ctx context.Context, op *Op) error {
	_, channel, ok := domain.ParseCloseTopicOpID(op.ID)
	if !ok || q.Conversations == nil {
		return nil
	}
	_, err := state.Mutate(ctx, q.Conversations, state.Key(op.Conversation), func(rec *state.ConversationRecord) error {
		if rec.Phase != state.PhaseClosed && rec.ClosedAt == nil {
			// A close-topic replayed from a feed after the conversation was
			// reopened must not archive a live thread.
			return nil
		}
		if !rec.ThreadArchived(channel) {
			rec.ThreadsArchived = append(rec.ThreadsArchived, channel)
		}
		return nil
	})
	return state.IgnoreNotFound(err)
}

// markDelivered records that a run's reply reached one channel's thread, so
// reconciliation stops re-deriving it.
//
// TWO WRITES, IN THIS ORDER: the run's delivery marker (Runs.Grow, which only
// ever grows the run and so never conflicts with the next run's own append),
// then the thread's undelivered-reply note (a record write, retried on
// conflict). The first is the fact — it is what stops the re-derivation — and
// the second is the observable note beside it. A crash between them leaves a
// run recorded delivered with a note still naming it; SettleDeliveredNote,
// which both delivery passes run for every run they skip as delivered, clears it.
// The reverse order would clear the note on a reply nothing yet records as
// delivered, and a crash then would hide an owed reply.
//
// A plain merge patch on `status.runs` replaced the whole array, so two
// threads' completions milliseconds apart each wrote the array they had read
// and the last one won (the system pack's fan-out test found it: console plus
// Telegram bound to one conversation, `delivered: [tg-ops]` forever). Grow
// re-reads and applies its one effect, which is what makes the second write
// safe where the first was not.
func (q *OpQueue) markDelivered(ctx context.Context, op *Op) error {
	reply, ok := domain.ParseRunReplyOpID(op.ID)
	channel, runID := reply.Channel, reply.RunID
	if !ok || q.Conversations == nil {
		// Same guard markThreadArchived carries: a queue with no store marks
		// nothing rather than panicking. The asymmetry was invisible because no
		// test had ever completed a run reply SUCCESSFULLY without one.
		return nil
	}
	key := state.Key(op.Conversation)
	runs, err := q.Runs.List(ctx, key)
	if err != nil {
		return state.IgnoreNotFound(err)
	}
	var run *state.Run
	for i := range runs {
		if runs[i].RunID == runID {
			run = &runs[i]
			break
		}
	}
	if run == nil {
		// The run aged out of the bounded list. Nothing is owed — a run that
		// is no longer recorded cannot be re-derived either.
		return nil
	}
	if run.DeliveredTo(channel) {
		return nil
	}
	if err := q.Runs.Grow(ctx, key, runID, state.Run{Delivered: []string{channel}}); err != nil {
		return state.IgnoreNotFound(err)
	}
	// Only the note naming THIS run is settled. A note naming an older run
	// is a reply still owed to the thread, and this one reaching it does not
	// pay that off.
	return clearUndeliveredNote(ctx, q.Conversations, key, channel, runID)
}

// clearUndeliveredNote empties the thread's undelivered-reply note when it
// names runID. Writes nothing when the thread is gone or the note names
// another run or none.
func clearUndeliveredNote(ctx context.Context, conversations state.Collection[state.ConversationRecord], key state.Key, channel, runID string) error {
	_, err := state.Mutate(ctx, conversations, key, func(rec *state.ConversationRecord) error {
		if b := rec.Thread(channel); b != nil && b.UndeliveredReply == runID {
			b.UndeliveredReply = ""
		}
		return nil
	})
	return state.IgnoreNotFound(err)
}

// markUndelivered records that a run's reply failed to reach one channel's
// thread, so an empty-looking chat thread is diagnosable from the Conversation
// object alone rather than only from manager logs (state-durability).
//
// Complete's own res.Error branch has already decided to Fail this task, so
// the bus (or reconciliation, once the task is finally dead) re-derives the
// send on its own; this is purely the observable half of that, and never the
// thing re-derivation depends on.
func (q *OpQueue) markUndelivered(ctx context.Context, op *Op) error {
	reply, ok := domain.ParseRunReplyOpID(op.ID)
	channel, runID := reply.Channel, reply.RunID
	if !ok || q.Conversations == nil {
		return nil
	}
	_, err := state.Mutate(ctx, q.Conversations, state.Key(op.Conversation), func(rec *state.ConversationRecord) error {
		if binding := rec.Thread(channel); binding != nil {
			binding.UndeliveredReply = runID
		}
		return nil
	})
	if err = state.IgnoreNotFound(err); err != nil {
		return fmt.Errorf("marking run %s undelivered on %s: %w", runID, channel, err)
	}
	return nil
}

// finishEnsureTopic records the thread an adapter created. Mutate re-reads and
// retries on a lost race, which is what keeps two channels' topics — completing
// within milliseconds of each other on a multi-channel conversation — from
// overwriting one another's binding, where a plain merge patch on
// `status.threads` let the second one win and the fan-out then had one thread
// forever.
func (q *OpQueue) finishEnsureTopic(ctx context.Context, op *Op, res domain.OpResult) error {
	cond := state.Condition{Type: ConditionTopicReady, Status: state.ConditionTrue, Reason: "TopicCreated",
		Message: channelMsgPrefix + op.Channel}
	switch {
	case res.Error != "":
		cond.Status = state.ConditionFalse
		cond.Reason = "AdapterError"
		cond.Message = channelMsgPrefix + op.Channel + ": " + res.Error
	case res.ThreadID == "":
		cond.Status = state.ConditionFalse
		cond.Reason = "AdapterError"
		cond.Message = channelMsgPrefix + op.Channel + ": adapter completed ensure-topic without a thread id"
	}
	_, err := state.Mutate(ctx, q.Conversations, state.Key(op.Conversation), func(rec *state.ConversationRecord) error {
		recordThread(rec, op, res, cond)
		return nil
	})
	if err != nil {
		return state.IgnoreNotFound(err)
	}
	if cond.Status == state.ConditionFalse {
		return fmt.Errorf("ensure-topic for %s: %s", op.Conversation, cond.Message)
	}
	return nil
}

const channelMsgPrefix = "channel "

// recordThread applies one completed ensure-topic to a conversation record:
// the thread binding it created or re-established, the claim it releases, and
// the TopicReady condition.
func recordThread(rec *state.ConversationRecord, op *Op, res domain.OpResult, cond state.Condition) {
	if cond.Status == state.ConditionTrue {
		bindThread(rec, op, res)
	}
	// async-command-bus design D-11 retires status.threads[].claim — nothing
	// in this process writes one any more (the BUS's own CommandID dedup
	// replaces the reconciler-level placeholder this cleared). Left in place
	// as a harmless no-op rather than removed: it still scrubs a value a
	// pre-upgrade replica wrote and never released, the one case a value can
	// still arrive here, and "a value found there is ignored" is true either
	// way — read or not, this op's own completion is what makes it stale.
	if b := rec.Thread(op.Channel); b != nil {
		b.Claim = nil
	}
	if cond.Status == state.ConditionTrue {
		// No longer archived: there is a live thread here again.
		kept := rec.ThreadsArchived[:0]
		for _, c := range rec.ThreadsArchived {
			if c != op.Channel {
				kept = append(kept, c)
			}
		}
		rec.ThreadsArchived = kept
	}
	rec.SetCondition(cond)
}

// bindThread records the thread a successful ensure-topic created or
// re-established.
func bindThread(rec *state.ConversationRecord, op *Op, res domain.OpResult) {
	binding := rec.Thread(op.Channel)
	if binding != nil && binding.ThreadID != "" {
		// A REOPEN re-establishing an archived thread. Whatever came back is
		// the thread now: an adapter that honoured the hint returns the same id
		// and the conversation continues where it left off, one that could not
		// returns a fresh one. Both are recorded the same way, because both are
		// the truth about that transport.
		binding.ThreadID = res.ThreadID
		binding.Claim = nil
		return
	}
	// Brand new thread — including a binding that so far carries only a
	// leftover claim (pre-async-command-bus-D-11 bookkeeping this process
	// never writes any more) and never a real thread id. Treated exactly as
	// "no binding at all": such a placeholder is bookkeeping about dispatch,
	// not a prior thread.
	readers := originReaders(rec, op.Channel)
	if binding == nil {
		// ReadTracked for EVERY channel, whether or not its adapter reports
		// reads: the backfill rule has to stay one rule, or "no readAt" would
		// mean "pre-upgrade" on some channels and "never seen" on others.
		rec.Threads = append(rec.Threads, state.ThreadBinding{
			Channel: op.Channel, ThreadID: res.ThreadID, ReadTracked: true, Readers: readers,
		})
		return
	}
	binding.ThreadID = res.ThreadID
	binding.ReadTracked = true
	binding.Readers = readers
	binding.Claim = nil
}

// originReaders is the new thread's reader marks. The person who STARTED this
// conversation has seen it — they typed it. Stamping their own watermark here,
// at the one moment their thread comes into existence, is what stops a
// conversation being presented back to its author as unread before any answer
// could exist. Their key only, everyone else's view is untouched, which is
// what makes this safe to do at all.
func originReaders(rec *state.ConversationRecord, channel string) []state.ReaderMark {
	o := rec.OriginReader
	if o == nil || o.Key == "" || o.Channel != channel {
		return nil
	}
	// Opaque RFC3339Nano string, never a time — see ThreadBinding.ReadAt's comment.
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return []state.ReaderMark{{Key: o.Key, ReadAt: &now}}
}

// Pending reports whether an op is queued, running or retrying (used by
// tests, and by the delete-conversation finalizer) — the local mirror, never
// the bus (design D-10).
func (q *OpQueue) Pending(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.init()
	return q.pending[id]
}

// opOriginNode names where an op came from. A conversation-bound op flows from
// its conversation; a bare notice (an unwired-source warning on a general
// surface) flows from the manager.
func opOriginNode(op *Op) *activity.NodeRef {
	if op.Conversation != "" {
		return activity.Node(activity.NodeConversation, op.Conversation)
	}
	return activity.Node(activity.NodeManager, activity.NodeManager)
}
