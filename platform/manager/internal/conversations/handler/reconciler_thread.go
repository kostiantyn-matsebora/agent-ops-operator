package handler

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/claimants"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// deliverThread enqueues the conversation's chat delivery and reports whether
// a topic binding is still owed. Everything that talks to a chat channel
// shares ONE short budget, so a command bus that cannot accept a message costs
// this reconcile seconds, not its whole deadline. Starting the agent comes
// after and must never wait on it: delivery is meant to run in PARALLEL with
// dispatch, never ahead of it.
func (r *ConversationReconciler) deliverThread(ctx context.Context, conv *state.ConversationRecord, runs []state.Run) (topicPending bool) {
	logger := log.FromContext(ctx)
	chatCtx, cancelChat := context.WithTimeout(ctx, r.chatBudget())
	defer cancelChat()
	if r.Ops != nil {
		// chat topics: enqueue asynchronously, one ensure-topic per bound
		// channel still missing its thread binding; ids land via op completion
		// (status patch), which re-triggers reconciliation. Requeue as a
		// fallback — op ids are stable per conversation×channel, so
		// re-enqueues dedup.
		waiting, err := r.ensureTopics(chatCtx, conv)
		if err != nil {
			logger.Error(err, "ensureTopics enqueue (continuing chat-less)")
		}
		topicPending = waiting
		// Every thread entry — the reopen notice, the escalation digest, each
		// input and each run's reply — goes through ONE function, in the order
		// it happened (design D-15). After ensureTopics on purpose: the
		// un-archive is claimed before a notice, so it lands somewhere that can
		// take it. Input delivery is PARALLEL to dispatch rather than sequenced
		// with it: the human reads the event while the agent is already
		// working, and a run that hangs or dies still leaves the thread saying
		// what happened. The op ids are stable, so re-deriving everything on
		// every pass is the BACKSTOP that makes a delivery derivable rather
		// than queue-resident.
		r.fanOutThread(chatCtx, conv, runs)
	}
	// The BACKSTOP for a member's result reaching its parent
	// (coordination-loop): the FAST PATH in `/work/done` marks a run
	// RoutedToParent once its append succeeds, and this re-derives any it
	// missed — a manager restart between the two, or a conflict the fast path
	// gave up retrying. Independent of chat topics entirely: a caused
	// conversation binds no channel, so this must not be gated on r.Ops.
	if r.Router != nil {
		if err := r.deliverMemberResults(chatCtx, conv, runs); err != nil {
			logger.Error(err, "re-deriving unrouted member results")
		}
	}
	return topicPending
}

// ensureTopics enqueues topic creation for every bound channel lacking a
// thread binding; reports whether any are still pending. Dangling channelRefs
// are skipped (that channel stays chat-less) without blocking the others.
func (r *ConversationReconciler) ensureTopics(ctx context.Context, conv *state.ConversationRecord) (bool, error) { //nolint:gocognit // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	pending := false
	var firstErr error
	for _, ref := range conv.ChannelRefs {
		existing := conv.ThreadFor(ref)
		archived := conv.ThreadArchived(ref)
		// A thread that exists and is not archived is a live thread: nothing to
		// do. A thread that exists and IS archived belongs to a conversation
		// that was closed and reopened, and needs re-establishing — carrying
		// its old id as a hint the adapter may honour or ignore.
		if existing != nil && !archived {
			continue
		}
		var ch agentopsv1alpha1.Channel
		if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: ref}, &ch); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if ch.Spec.Adapter == "" {
			continue
		}
		pending = true
		// async-command-bus design D-11: dispatch unconditionally, every pass.
		// The reconciler-level claim this used to gate on (durable-chat-ops-
		// broker's status.threads[].claim) is retired — OpQueue.EnqueueEnsureTopic
		// derives a stable per-conversation×channel CommandID (ops.go), and the
		// BUS dedups a resubmission while one is pending/running/retrying/
		// recently-succeeded. A second writer racing a claim write was the thing
		// the old placeholder guarded against; the bus's own dedup window makes
		// that guard redundant rather than merely harmless to skip.
		d := r.topicDescriptor(ctx, conv)
		if existing != nil {
			d.PreviousThreadID = *existing
		}
		r.Ops.EnqueueEnsureTopic(ctx, &ch, conv, d)
	}
	return pending, firstErr
}

// claimEnsureTopic, holdsLiveClaim and setClaim — the reconciler-level
// status.threads[].claim placeholder that used to gate dispatch above — are
// RETIRED (async-command-bus design D-11): OpQueue.EnqueueEnsureTopic's own
// stable per-conversation×channel CommandID is what the bus now dedups a
// resubmission against, so a second writer racing a claim write is no
// longer a thing dispatch here needs to guard against. A value still found
// in status.threads[].claim on upgrade (or written by a pre-upgrade
// replica) is never read for a decision again.

// topicDescriptor describes a conversation's thread for the adapter to NAME.
// The manager supplies facts — route, source, title, labels, lane — and no
// formatting: Telegram caps forum topics at 128 characters and takes no markup,
// a web chat has neither limit, and neither constraint belongs here.
func (r *ConversationReconciler) topicDescriptor(ctx context.Context, conv *state.ConversationRecord) channelscontract.TopicDescriptor {
	d := channelscontract.TopicDescriptor{
		Conversation: conv.Name,
		Title:        conv.Title,
		Pipeline:     r.inferredPipeline(ctx, conv),
	}
	// The FIRST input is what opened the conversation, so it names the lane and
	// the source the topic is about; later recurrences share both.
	for _, in := range r.openingInputs(ctx, conv) {
		if o := in.Origin; o != nil {
			d.Source, d.Kind = o.Name, o.SignalKind
			if payload, ok := inputBlob(ctx, r.Blobs, &in); ok {
				d.Labels = payload.Labels
			}
			break
		}
	}
	return d
}

// openingInputs lists the inputs a conversation still holds on its input queue,
// oldest first. The first is what opened it.
func (r *ConversationReconciler) openingInputs(ctx context.Context, conv *state.ConversationRecord) []state.InputItem {
	waiting, err := r.Inputs.Waiting(ctx, conv.Name)
	if err != nil {
		log.FromContext(ctx).Error(err, "reading the inputs of a conversation", "conversation", conv.Name)
	}
	items := make([]state.InputItem, 0, len(waiting))
	for i := range waiting {
		items = append(items, waiting[i].Item)
	}
	return items
}

// inferredPipeline names the route that originated a conversation, or "" when
// the bindings are ambiguous. Conversations record no pipelineRef on purpose —
// this is the same inference /status and the console already use, and a blank
// answer is the honest one rather than a guess.
func (r *ConversationReconciler) inferredPipeline(ctx context.Context, conv *state.ConversationRecord) string {
	if p := claimants.PipelineForConversation(ctx, r.Client, r.Namespaces.Control, conv); p != nil {
		return p.Name
	}
	return ""
}

// fanOutThread is the reconciler's call into the one thread fan-out point
// (channelshandler.FanOutThread), plus the two pieces of bookkeeping only it owns: the
// DeliveryPending condition naming the channels still owed an answer, and the
// backfill of runs a pre-tracking manager wrote.
//
// Two facts keep it safe to run on EVERY reconcile:
//
//   - the op id is stable per conversation, input or run, and channel, so
//     re-enqueues dedup against the bus's pending and settled window, and the
//     CR's markers cover the window after a restart, when both are empty;
//   - a run written by a manager that did NOT track delivery is BACKFILLED as
//     delivered rather than sent (see RunStatus.DeliveryTracked). That is the
//     one migration hazard: without it, upgrading would re-post every recent
//     answer to every bound thread.
func (r *ConversationReconciler) fanOutThread(ctx context.Context, conv *state.ConversationRecord, runs []state.Run) {
	owed, err := r.peers().FanOutThread(ctx, conv.Name)
	if err != nil {
		log.FromContext(ctx).Error(err, "fan out the thread", "conversation", conv.Name)
	}
	if len(conv.ChannelRefs) == 0 || len(runs) == 0 {
		return
	}
	r.setDeliveryPendingCondition(ctx, conv, owed)
	var backfill []string
	for i := range runs {
		if !runs[i].DeliveryTracked {
			backfill = append(backfill, runs[i].RunID)
		}
	}
	if len(backfill) == 0 {
		return
	}
	if err := r.backfillDelivered(ctx, conv, backfill, runs); err != nil {
		log.FromContext(ctx).Error(err, "re-deriving undelivered run replies")
	}
}

// deliverMemberResults is the reconciler backstop for coordination-loop's
// "member's result becomes an input on its parent" rule: any run on THIS
// conversation not yet marked RoutedToParent gets appended again (idempotent
// per its dedup id) and marked once that succeeds.
func (r *ConversationReconciler) deliverMemberResults(ctx context.Context, conv *state.ConversationRecord,
	runs []state.Run) error {

	if conv.CausedBy == nil {
		return nil
	}
	var firstErr error
	for i := range runs {
		run := &runs[i]
		if run.RoutedToParent {
			continue
		}
		// Keyed on conv.ID, not conv.Name (conversation-identity Decision 6),
		// and must match internal/httpapi/server.go's fast-path dedup string
		// exactly — this is that same append's backstop, not a second event.
		dedup := "member:" + conv.ID + ":" + run.RunID
		if err := r.Router.AppendMemberResult(ctx, conv, dedup, run.Result); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := r.Runs.Grow(ctx, state.Key(conv.Name), run.RunID,
			state.Run{RoutedToParent: true}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// setDeliveryPendingCondition names the channels still owed an answer.
//
// True carries the channel names, because "delivery is pending" without saying
// where is not actionable — one wedged transport among three bound channels
// looks identical to all three being down.
func (r *ConversationReconciler) setDeliveryPendingCondition(ctx context.Context,
	conv *state.ConversationRecord, owed map[string]bool) {

	cond := state.Condition{
		Type: ConditionDeliveryPending, Status: state.ConditionFalse,
		Reason: "AllDelivered", Message: "every recorded run has reached every bound thread",
	}
	if len(owed) > 0 {
		names := make([]string, 0, len(owed))
		for c := range owed {
			names = append(names, c)
		}
		sort.Strings(names) // stable: a condition that reshuffles reads as a change
		cond.Status = state.ConditionTrue
		cond.Reason = "Undelivered"
		cond.Message = "answers recorded but not yet posted to: " + strings.Join(names, ", ")
	}
	// Nothing to say about a conversation that has never produced an answer.
	if cond.Status == state.ConditionFalse && conv.FindCondition(ConditionDeliveryPending) == nil {
		return
	}
	// Unchanged writes nothing: Mutate does not spend a write per reconcile.
	if err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) { c.SetCondition(cond) }); err != nil {
		log.FromContext(ctx).Error(err, "patching DeliveryPending condition", "conversation", conv.Name)
	}
}

// backfillDelivered records pre-upgrade runs as delivered to every bound
// channel WITHOUT enqueueing anything. Their replies were posted by the manager
// that ran them; the markers simply did not exist yet.
func (r *ConversationReconciler) backfillDelivered(ctx context.Context, conv *state.ConversationRecord,
	runIDs []string, runs []state.Run) error {

	byID := map[string]*state.Run{}
	for i := range runs {
		byID[runs[i].RunID] = &runs[i]
	}
	for _, id := range runIDs {
		run := byID[id]
		if run == nil || run.DeliveryTracked {
			continue
		}
		// Tracked from here on, and already delivered as far as anyone can
		// tell — which is the honest record: this manager never owed it.
		err := r.Runs.Grow(ctx, state.Key(conv.Name), id, state.Run{
			DeliveryTracked: true, Delivered: conv.ChannelRefs,
		})
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return fmt.Errorf("backfilling delivery markers on %s: %w", conv.Name, err)
		}
	}
	return nil
}

// degradedSuffix names a pod started without its context volume, so the reason
// is on the hop rather than only in a condition.
func degradedSuffix(degraded bool) string { //nolint:revive // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	if degraded {
		return " WITHOUT its context volume (repeated storage failures)"
	}
	return ""
}

// inputBlob reads the out-of-line payload of an input. It reports false when
// the payload is inline or the blob is gone (pruned once processed).
func inputBlob(ctx context.Context, blobs state.Blobs, item *state.InputItem) (state.Blob, bool) {
	if item.PayloadRef == "" {
		return state.Blob{}, false
	}
	blob, err := blobs.Get(ctx, item.PayloadRef)
	if err != nil {
		return state.Blob{}, false
	}
	return blob, true
}
