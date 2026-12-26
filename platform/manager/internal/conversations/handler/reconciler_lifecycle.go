package handler

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
	coordinationcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// autoClose closes a FINISHED conversation that has been idle for the window,
// and requeues for the moment it expires when it has not.
//
// Self-scheduled rather than swept: the reconciler is already invoked per
// conversation with exactly the state this decision needs, so a periodic List
// would re-read everything to act on almost nothing — and would produce the
// burst the requeue avoids.
func (r *ConversationReconciler) autoClose(ctx context.Context, conv *state.ConversationRecord, //nolint:revive // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	runs []state.Run, podExists bool) (ctrl.Result, error) {

	if !r.AutoCloseEnabled || r.AutoCloseIdleAge <= 0 || r.Router == nil {
		return ctrl.Result{}, nil
	}
	if podExists || inputqueue.NeedsWorker(conv, inputqueue.Queued(ctx, r.Inputs, conv.Name)) || !finished(conv, runs) {
		return ctrl.Result{}, nil
	}
	idle := time.Since(lastActivity(conv, runs))
	if idle < r.AutoCloseIdleAge {
		return ctrl.Result{RequeueAfter: jitter(r.AutoCloseIdleAge - idle)}, nil
	}
	log.FromContext(ctx).Info("auto-closing an idle finished conversation",
		"conversation", conv.Name, "idleFor", idle.Round(time.Minute), "window", r.AutoCloseIdleAge)
	return ctrl.Result{}, r.autoCloseConversation(ctx, conv, idle)
}

// escalateBudgetExceeded hands a root that outran its deadline to a person. It
// closes nothing, so no cascade is enqueued: members stay alive and idle for
// the next root input, which opens a fresh budget window.
func (r *ConversationReconciler) escalateBudgetExceeded(ctx context.Context, conv *state.ConversationRecord, digest string) error {
	_, err := command.SendWithContext[coordinationcontract.Escalate, coordinationcontract.Escalated](r.Commands, ctx,
		coordinationcontract.Escalate{Conversation: conv.Name, Reason: digest})
	return err
}

func (r *ConversationReconciler) autoCloseConversation(ctx context.Context, conv *state.ConversationRecord, idle time.Duration) error {
	if r.Commands == nil {
		return r.Router.AutoCloseConversation(ctx, conv, idle)
	}
	final := conversationtask.CloseCommand{
		Conversation: conv.Name, CloseKind: conversationtask.CloseAuto, IdleForMS: idle.Milliseconds(),
	}
	// A plain auto-close's cascade members carry no reason verbatim either
	// (closeConversation's own cascadeCloseMembers call never did) — "" to
	// match.
	return r.postCloseCascade(ctx, conv.ID, conv.Name, "", final)
}

// postCloseCascade lists rootID's own causedBy subtree
// (chat.Router.Descendants) and posts one CascadeMember CloseCommand per LIVE
// descendant (conversationtask.CloseCascade) ahead of final, in order —
// this reconciler's own analogue of httpapi's closeCascadeCommands, over
// the same command.PostBatch mechanic. rootID resolves the subtree
// (conversation-identity Decision 6: causedBy holds ID, not Name); rootName
// is still what the built commands display and key on, since every "conv"
// command's ordering key stays Name throughout.
func (r *ConversationReconciler) postCloseCascade(ctx context.Context, rootID, rootName, reason string, final conversationtask.CloseCommand) error {
	descendants, err := r.Router.Descendants(ctx, rootID)
	if err != nil {
		return err
	}
	_, err = command.PostBatchWithContext(r.Commands, ctx, conversationtask.CloseCascade(rootID, rootName, reason, descendants, final))
	return err
}

// finished reports whether a conversation has nothing left to do. It gates
// autoclose and nothing else.
//
// The delivery clause is not decoration: a conversation reaches Idle the
// instant POST /work/done records the result, while the reply may still be an
// unclaimed send op. A long window makes that unlikely, not impossible — an
// adapter down for the length of the window is exactly when it happens — and
// closing then archives the thread out from under the answer.
func finished(conv *state.ConversationRecord, runs []state.Run) bool {
	return conv.Phase == state.PhaseIdle && allRunsDelivered(conv, runs)
}

// allRunsDelivered reports whether every recorded run reached every bound
// channel. A conversation with no bound channels is trivially delivered — there
// is no thread for an answer to be owed to.
func allRunsDelivered(conv *state.ConversationRecord, runs []state.Run) bool {
	if len(conv.ChannelRefs) == 0 {
		return true
	}
	for i := range runs {
		run := &runs[i]
		if !run.DeliveryTracked {
			continue // pre-upgrade run: backfilled as delivered, never sent
		}
		for _, ref := range conv.ChannelRefs {
			if !run.DeliveredTo(ref) {
				return false
			}
		}
	}
	return true
}

// lastActivity is the autoclose window's origin: the most recent thing that
// happened, falling back to creation only for a conversation that never ran.
//
// Idle time, never lifetime. A creation clock would close a conversation that
// answered an hour ago simply because it was opened last week, which is the one
// outcome nobody asks for. This is the same instant the console shows as the
// conversation's age, so the list and the behaviour agree.
func lastActivity(conv *state.ConversationRecord, runs []state.Run) time.Time {
	var last time.Time
	note := func(t time.Time) {
		if t.After(last) {
			last = t
		}
	}
	if conv.LastActivity != nil {
		note(*conv.LastActivity)
	}
	for i := range runs {
		if f := runs[i].FinishedAt; f != nil {
			note(*f)
		}
	}
	// Creation is the FALLBACK, not a floor: a conversation that has run is
	// measured from its work, never from when it was opened. Taking the max
	// with creation instead would make a freshly-adopted conversation look busy
	// for a whole window because the object is young.
	if last.IsZero() {
		return conv.CreatedAt
	}
	return last
}

// FinalizerCloseTopics holds a deleting conversation just long enough to
// archive its chat threads.
const FinalizerCloseTopics = "agentops.dev/close-topics"

// DefaultCloseTopicGrace bounds how long deletion may wait on close-topic ops.
// An adapter that is down, or one that does not implement the kind, must never
// wedge a deletion — after this the finalizer is released and the thread is
// left open, which a person can fix by hand.
const DefaultCloseTopicGrace = 2 * time.Minute

func (r *ConversationReconciler) closeGrace() time.Duration {
	if r.CloseTopicGrace > 0 {
		return r.CloseTopicGrace
	}
	return DefaultCloseTopicGrace
}

// reconcileClosed is the whole of a closed conversation's lifecycle: tear down
// what costs something, archive the threads, and stop.
//
// The teardown is the SAME teardown deletion used to get for free through
// ownerRef GC — the runtime pod and the MCP ConfigMap — done explicitly now
// that the object survives its close. Releasing the pod is what returns the
// capacity slot, so a Pending conversation is admitted on the next pass.
//
// Archiving here rather than in the finalizer is what retires close-topic's
// status as the one non-derivable op. It was the exception only because it was
// enqueued while the object was disappearing; the object now survives, so a
// thread missing from status.threadsArchived is an archive still owed, and this
// pass re-derives it after any restart. The op id is stable per
// conversation×channel, so enqueueing on every pass dedups.
func (r *ConversationReconciler) reconcileClosed(ctx context.Context, conv *state.ConversationRecord) (ctrl.Result, error) { //nolint:gocognit // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	if err := r.releaseWorkload(ctx, conv); err != nil {
		return ctrl.Result{}, err
	}
	if conv.Inflight != nil || conv.RuntimePod != "" {
		if err := r.clearRun(ctx, conv); err != nil {
			return ctrl.Result{}, err
		}
	}

	if r.Ops != nil {
		for _, t := range conv.Threads {
			// No topic was ever created on this channel when ThreadID is empty —
			// ensure-topic never succeeded. There is nothing to close yet, and an
			// op carrying an empty thread id can only ever be rejected (every
			// adapter's close-topic handler validates it), so enqueueing it would
			// retry forever and log an error every pass. Leave it unarchived: the
			// next pass re-evaluates, and a later successful ensure-topic enqueues
			// close-topic normally once a real thread id exists.
			if conv.ThreadArchived(t.Channel) || t.ThreadID == "" {
				continue
			}
			// a gone channel has nothing left to archive on it
			if ch := r.servingChannel(ctx, t.Channel); ch != nil {
				cctx, cancel := context.WithTimeout(ctx, r.chatBudget())
				r.Ops.EnqueueCloseTopic(cctx, ch, t.ThreadID, conv)
				cancel()
			}
		}
	}
	return r.autoDelete(ctx, conv)
}

// servingChannel reads a Channel that names an adapter, or nil when it is gone
// or names none.
func (r *ConversationReconciler) servingChannel(ctx context.Context, name string) *agentopsv1alpha1.Channel {
	var ch agentopsv1alpha1.Channel
	if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: name}, &ch); err != nil || ch.Spec.Adapter == "" {
		return nil
	}
	return &ch
}

// enqueueDeleteConversations tells every serving thread the conversation is
// gone and reports whether any such op is still pending.
func (r *ConversationReconciler) enqueueDeleteConversations(ctx context.Context, conv *state.ConversationRecord) bool {
	outstanding := false
	for _, t := range conv.Threads {
		ch := r.servingChannel(ctx, t.Channel) // gone or adapterless: nobody left to tell
		if ch == nil {
			continue
		}
		// delete-conversation, NOT close-topic — whether or not this
		// conversation was closed first. A closed conversation's threads
		// were told it could be reopened; deletion makes that false, and
		// correcting it is the whole point. Sending both would leave an
		// adapter guessing whether the pair meant one ending or two.
		dctx, cancel := context.WithTimeout(ctx, r.chatBudget())
		r.Ops.EnqueueDeleteConversation(dctx, ch, t.ThreadID, conv)
		cancel()
		if r.Ops.DeleteOpPending(ctx, conv, t.Channel) {
			outstanding = true
		}
	}
	return outstanding
}

// releaseWorkload deletes a conversation's runtime pod and MCP ConfigMap,
// explicitly, on close and on delete (state-store design D-7). The owner
// reference SetControllerReference puts on both stays as a second net, but
// it only works while the owner is a Kubernetes object — and envtest runs no
// garbage collector — so the release must not depend on it.
//
// Grace 0: the run, if any, was abandoned and nobody is waiting for its
// output, so a graceful shutdown would only hold the capacity slot longer.
// Absence is not an error: both are routinely already gone.
func (r *ConversationReconciler) releaseWorkload(ctx context.Context, conv *state.ConversationRecord) error {
	pod := &corev1.Pod{}
	pod.Namespace, pod.Name = r.Namespaces.Conversations, kernel.PodName(conv.Name)
	if err := r.Delete(ctx, pod, client.GracePeriodSeconds(0)); err != nil && !apierrors.IsNotFound(err) {
		return err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	cm := &corev1.ConfigMap{}
	cm.Namespace, cm.Name = r.Namespaces.Conversations, domain.MCPConfigMapName(conv.Name)
	if err := r.Delete(ctx, cm); err != nil && !apierrors.IsNotFound(err) {
		return err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	return nil
}

// autoDelete reclaims a conversation that has been CLOSED for longer than the
// window, and requeues for the moment it expires when it has not.
//
// Measured from status.closedAt, so a reopen — which clears that stamp — stops
// the clock. Applies to Closed conversations only: a never-closed conversation
// is never auto-deleted however idle it is, because the two stages are separate
// decisions with separate flags.
func (r *ConversationReconciler) autoDelete(ctx context.Context, conv *state.ConversationRecord) (ctrl.Result, error) {
	if !r.AutoDeleteEnabled || r.AutoDeleteClosedAge <= 0 || conv.ClosedAt == nil {
		return ctrl.Result{}, nil
	}
	elapsed := time.Since(*conv.ClosedAt)
	if elapsed < r.AutoDeleteClosedAge {
		return ctrl.Result{RequeueAfter: jitter(r.AutoDeleteClosedAge - elapsed)}, nil
	}
	log.FromContext(ctx).Info("auto-deleting a long-closed conversation",
		"conversation", conv.Name, "closedFor", elapsed.Round(time.Minute), "window", r.AutoDeleteClosedAge)
	if r.Router != nil {
		// Members go first, leaves to root, so no member outlives its parent.
		return ctrl.Result{}, r.Router.DeleteTree(ctx, conv.Name)
	}
	return ctrl.Result{}, r.Conversations.Delete(ctx, state.Key(conv.Name))
}

// jitter spreads a requeue by up to 10%, so an install whose conversations all
// become eligible at manager start does not act on them in one instant. The
// first pass on an established backlog is the dangerous one: every close
// enqueues a farewell and a close-topic op per bound thread.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return time.Second
	}
	return d + time.Duration(rand.Int63n(int64(d/10)+1)) //nolint:gosec // jitter spreads a requeue, it is no security value
}

// finalizeClose tells a deleting conversation's threads that it is gone, then
// lets go.
//
// EVERY deletion takes this path — autodelete, a surface's delete verb, and a
// direct `kubectl delete` — and every one of them owes the bound threads a
// correction, because a closed conversation's last word to them was that it
// could be reopened.
//
// Enqueueing on every pass is safe — the op id is stable per
// conversation×channel, so it dedups against both the pending op and the
// completed one.
func (r *ConversationReconciler) finalizeClose(ctx context.Context, conv *state.ConversationRecord) (ctrl.Result, error) {
	logger := log.FromContext(ctx)
	if !slices.Contains(conv.Finalizers, FinalizerCloseTopics) {
		return ctrl.Result{}, nil
	}

	// Free the slot now rather than at the end of the grace: /close on a
	// working conversation abandons the run, and a pod nobody is waiting on
	// must not hold capacity for two more minutes.
	if err := r.releaseWorkload(ctx, conv); err != nil {
		return ctrl.Result{}, err
	}

	outstanding := false
	if r.Ops != nil {
		outstanding = r.enqueueDeleteConversations(ctx, conv)
	}
	if outstanding && time.Since(*conv.DeletionRequestedAt) < r.closeGrace() {
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}
	if outstanding {
		logger.Info("close-topic grace expired; releasing the conversation with threads still open",
			"conversation", conv.Name)
	}
	// The conversation is about to go. What it owns outside its record goes
	// with it, by the manager's own act: nothing may depend on a garbage
	// collector, which envtest does not run and a state store need not have.
	if err := r.releaseInputBlobs(ctx, conv); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Inputs.Purge(ctx, conv.Name); err != nil {
		return ctrl.Result{}, err
	}
	err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.Finalizers = slices.DeleteFunc(c.Finalizers, func(f string) bool { return f == FinalizerCloseTopics })
	})
	return ctrl.Result{}, state.IgnoreNotFound(err)
}

// releaseInputBlobs deletes the out-of-line body of every input still queued
// on conv: its input queue (read before the queue is purged, since the purge
// removes the messages that name the blobs) and any legacy input a release
// before this one left on the record. An input
// already consumed had its blob removed when its run was settled, so what is
// still queued is exactly what a deleted conversation would otherwise leave
// behind. Deleting a blob that is already gone is not an error, so a retry
// after a partial pass is safe.
func (r *ConversationReconciler) releaseInputBlobs(ctx context.Context, conv *state.ConversationRecord) error {
	items := conv.LegacyPendingInputs()
	waiting, err := r.Inputs.Waiting(ctx, conv.Name)
	if err != nil {
		return err
	}
	for i := range waiting {
		items = append(items, waiting[i].Item)
	}
	for _, in := range items {
		if in.PayloadRef == "" {
			continue
		}
		if err := r.Blobs.Delete(ctx, in.PayloadRef); err != nil {
			return fmt.Errorf("release the blob of input %q of %q: %w", in.ID, conv.Name, err)
		}
	}
	return nil
}
