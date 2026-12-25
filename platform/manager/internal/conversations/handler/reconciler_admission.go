package handler

import (
	"context"
	"slices"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelscontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// admitWorker gates a conversation needing a pod it does not have: the start
// backoff, the storage breaker, then capacity. done reports the pass ends here
// with result and err.
func (r *ConversationReconciler) admitWorker(ctx context.Context, conv *state.ConversationRecord, pass passState) (ctrl.Result, bool, error) {
	if pass.podExists {
		return ctrl.Result{}, false, nil
	}
	// Still inside the backoff after a failed start: do not recreate the pod
	// yet. Requeue for exactly as long as is left, so recovery is prompt
	// without polling. Judged on the conversation as it stands NOW, since
	// reaping an exited pod may have cleared its inflight unit.
	if inputqueue.NeedsWorker(conv, inputqueue.Queued(ctx, r.Inputs, conv.Name)) {
		if wait := r.runtimeStartCooldown(ctx, conv, time.Now()); wait > 0 {
			return ctrl.Result{RequeueAfter: wait}, true, nil
		}
	}
	if !pass.needsWorker {
		return ctrl.Result{}, false, nil
	}
	if result, done, holdErr := r.holdForStorage(ctx, conv); done {
		return result, true, holdErr
	}

	// CAPACITY — before anything is provisioned. A conversation that
	// cannot be admitted gets no chat topic, no MCP ConfigMap, no pod and no
	// dispatch: suppressing the TOPIC is the point of the Pending phase, since
	// it is what stops a thousand signals from becoming a thousand chat threads
	// before anyone has looked at the first one. A conversation needing no
	// worker skips the gate entirely — it costs nothing and waits for nothing.
	admitted, err := r.admit(ctx, conv)
	if err != nil {
		return ctrl.Result{}, true, err
	}
	if !admitted {
		return ctrl.Result{RequeueAfter: pendingRequeue}, true, r.enterPending(ctx, conv)
	}
	return ctrl.Result{}, false, nil
}

// holdForStorage is STORAGE BEFORE CAPACITY. While context storage is being
// treated as an outage, provisioning a pod only reproduces the failure and
// burns the volume's patience — 466 failed attaches in fifteen hours is what
// that looks like. Hold the work instead: the input stays pending, the
// conversation stays Pending with a reason that says STORAGE rather than
// queue, and nothing is failed.
//
// One canary is let through per probe interval. Its own pod reaching
// Running is what closes the breaker (see recordPodStarted) — the
// provisioning edge cannot wait on a run to report success, because
// with no pod there is no run.
func (r *ConversationReconciler) holdForStorage(ctx context.Context, conv *state.ConversationRecord) (ctrl.Result, bool, error) {
	if r.StorageBreaker == nil {
		return ctrl.Result{}, false, nil
	}
	open, since := r.StorageBreaker.Open()
	if !open {
		return ctrl.Result{}, false, nil
	}
	if !r.StorageBreaker.ProbeDue(time.Now()) {
		return ctrl.Result{RequeueAfter: pendingRequeue}, true,
			r.enterPendingFor(ctx, conv, ReasonStorageUnavailable,
				"context storage has been unreachable across this install since "+
					since.Format(time.RFC3339)+"; work is held, not failed")
	}
	r.StorageBreaker.Probing(conv.Name)
	log.FromContext(ctx).Info("letting one canary attempt through to re-test context storage",
		"conversation", conv.Name)
	return ctrl.Result{}, false, nil
}

// capRequeue bounds a reconcile result's requeue to at most `extra`, when
// `extra` is set — the mechanism a Coordinator-rooted conversation's own
// deadline uses to guarantee a revisit no later than the deadline itself,
// without pre-empting whatever sooner requeue the rest of this pass already
// chose.
func capRequeue(result ctrl.Result, extra time.Duration) ctrl.Result {
	if extra <= 0 {
		return result
	}
	if result.RequeueAfter <= 0 || extra < result.RequeueAfter {
		result.RequeueAfter = extra
	}
	return result
}

// liveRuntimePods lists the runtime pods that consume capacity: Running or
// Pending. A pod that has exited holds nothing.
func (r *ConversationReconciler) liveRuntimePods(ctx context.Context, ns string) ([]corev1.Pod, error) {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(ns),
		client.MatchingLabels{kernel.LabelApp: kernel.LabelAppValue}); err != nil {
		return nil, err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	var live []corev1.Pod
	for _, p := range pods.Items { //nolint:gocritic // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
		if p.Status.Phase == corev1.PodRunning || p.Status.Phase == corev1.PodPending {
			live = append(live, p)
		}
	}
	return live, nil
}

// waitingFIFO is the conversations of pool p waiting for a worker, oldest
// first.
//
// The waiting set is defined by PODS, not by phase: a conversation that
// needs a worker and holds none is waiting, whether it has been marked
// Pending yet or has only just been created. Keying on phase would let a
// brand-new conversation reconciled first jump an older one.
func (r *ConversationReconciler) waitingFIFO(ctx context.Context, all []state.ConversationRecord, hasPod map[string]bool, p pool) []state.ConversationRecord {
	now := time.Now()
	var waiting []state.ConversationRecord
	for i := range all {
		c := &all[i]
		if poolOf(*c, nil) != p {
			continue
		}
		if c.DeletionRequestedAt != nil || hasPod[c.ID] || !inputqueue.NeedsWorker(c, inputqueue.Queued(ctx, r.Inputs, c.Name)) {
			continue
		}
		// Closed is inert: it will never be given a pod, so leaving it in the
		// waiting set would let a conversation nobody will ever admit sit ahead
		// of a Pending one in FIFO order and starve it. Its inputs, if it was
		// closed holding any, stay on the object untouched — they are part of
		// the record a reopen restores, not work owed.
		//
		// A conversation still serving out a start-failure backoff will not be
		// given a pod on this pass, so it must not hold the FIFO head either.
		// Leaving it there reproduces the outage this whole mechanism exists to
		// end, one layer up: the oldest conversation cannot start, and every
		// conversation behind it waits on a slot nobody is going to take.
		if c.Phase == state.PhaseClosed || r.runtimeStartCooldown(ctx, c, now) > 0 {
			continue
		}
		waiting = append(waiting, *c)
	}
	sort.Slice(waiting, func(i, j int) bool {
		if !waiting[i].CreatedAt.Equal(waiting[j].CreatedAt) {
			return waiting[i].CreatedAt.Before(waiting[j].CreatedAt)
		}
		return waiting[i].Name < waiting[j].Name // stable tiebreak within a second
	})
	return waiting
}

// admit decides whether this conversation may take a capacity slot now, IN
// ITS OWN POOL (separate-member-slot-pool design D-1/D-2) — conversations
// and members never compete for the same slot, and a full pool never blocks
// the other.
//
// Both halves come from the same two lists every conversation reads — the live
// runtime pods of its pool and the pool's own conversations waiting for one —
// so admission order is stable across reconciles without a leader-elected
// scheduler or a queue object. Order is FIFO by creation time, full stop: no
// priority, no fairness classes between pipelines.
//
// A slot counts as free when the pool's cap is not reached, or when a live
// pod of that SAME pool is EVICTABLE (its conversation has nothing inflight
// and nothing queued) — createRuntimePod does the eviction, and admitting on
// that basis is what keeps a burst from blocking behind a worker that is
// doing nothing.
func (r *ConversationReconciler) admit(ctx context.Context, conv *state.ConversationRecord) (bool, error) {
	p := poolOf(*conv, nil)
	live, free, err := r.freeSlots(ctx, p)
	if err != nil {
		return false, err
	}
	// Keyed by the pod's conversation-ID label, never its Name label: a pod
	// outliving its deleted conversation must not be read as a same-named
	// conversation's own pod (conversation-identity).
	hasPod := map[string]bool{}
	for _, pd := range live { //nolint:gocritic // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
		if id := pd.Labels[kernel.LabelConversationID]; id != "" {
			hasPod[id] = true
		}
	}

	if free <= 0 {
		free = r.evictableCount(ctx, live)
	}
	if free <= 0 {
		return false, nil
	}

	all, err := r.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		return false, err
	}
	waiting := r.waitingFIFO(ctx, all, hasPod, p)
	for i := range waiting {
		if waiting[i].Name == conv.Name {
			return i < free, nil
		}
	}
	// Not in the list (a stale cache read of our own inputs) — the fresh
	// re-check in createRuntimePod is the backstop.
	return len(waiting) < free, nil
}

// conversationForPod resolves a live runtime pod to its conversation through
// the ID label, never the Name label — a pod of a deleted conversation must
// not be adopted by a new one created under the same Name
// (conversation-identity, Decision 7). ok is false when the label is absent
// or no record carries that ID.
func (r *ConversationReconciler) conversationForPod(ctx context.Context, p *corev1.Pod) (state.ConversationRecord, bool, error) {
	id := p.Labels[kernel.LabelConversationID]
	if id == "" {
		return state.ConversationRecord{}, false, nil
	}
	list, err := r.Conversations.List(ctx, state.ByID, id)
	if err != nil || len(list) == 0 {
		return state.ConversationRecord{}, false, err
	}
	return list[0], true, nil
}

// evictableCount reports how many of the given live pods could be freed for
// waiting work: those whose conversation has nothing inflight and nothing
// queued. Eviction deletes only the pod — the conversation and its session
// survive and it gets a fresh pod on its next input. Pool-blind: the caller
// passes a list already scoped to one pool (freeSlots/splitPools), so this
// never reaches across pools.
func (r *ConversationReconciler) evictableCount(ctx context.Context, live []corev1.Pod) int {
	n := 0
	for i := range live {
		c, ok, err := r.conversationForPod(ctx, &live[i])
		if err != nil || !ok {
			continue
		}
		if !inputqueue.NeedsWorker(&c, inputqueue.Queued(ctx, r.Inputs, c.Name)) {
			n++
		}
	}
	return n
}

// enterPending parks an unadmitted conversation and tells the person waiting,
// ONCE. The phase is patched before the notice so a reconcile storm cannot
// produce a second one; a notice lost to a crash in that window is preferable
// to a channel repeating itself every 30 seconds.
// ReasonStorageUnavailable marks a conversation held because context storage
// is unreachable, as opposed to one waiting for a capacity slot.
//
// The two look identical from outside — a queue that has stopped moving — and
// demand opposite responses: one is "wait", the other is "your storage is
// broken". Fifteen hours were lost to not being able to tell them apart.
const ReasonStorageUnavailable = "StorageUnavailable"

// enterPendingFor holds a conversation in Pending and records WHY on the
// RuntimeStarted condition, so a queue that has stopped moving explains itself
// where an operator is already looking.
func (r *ConversationReconciler) enterPendingFor(ctx context.Context, conv *state.ConversationRecord, reason, message string) error {
	// Written only on an actual change: Mutate skips a write that changes nothing.
	if err := state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		c.SetCondition(state.Condition{
			Type:    ConditionRuntimeStarted,
			Status:  state.ConditionFalse,
			Reason:  reason,
			Message: message,
		})
	}); err != nil {
		return err
	}
	return r.enterPending(ctx, conv)
}

func (r *ConversationReconciler) enterPending(ctx context.Context, conv *state.ConversationRecord) error {
	if conv.Phase == state.PhasePending {
		return nil
	}
	if err := r.setPhase(ctx, conv, state.PhasePending); err != nil {
		return err
	}
	r.notifyQueued(ctx, conv)
	return nil
}

// notifyQueued posts one "waiting for capacity" notice for a conversation that
// just entered Pending. A pending conversation usually has NO thread — that is
// what the phase suppresses — so the notice goes to the originating channel's
// general surface; a conversation that already earned a thread on an earlier
// admission is told there instead, where the person is looking.
func (r *ConversationReconciler) notifyQueued(ctx context.Context, conv *state.ConversationRecord) {
	if r.Ops == nil || len(conv.ChannelRefs) == 0 {
		return
	}
	ref := conv.ChannelRefs[0]
	var ch agentopsv1alpha1.Channel
	if err := r.Get(ctx, types.NamespacedName{Namespace: r.Namespaces.Control, Name: ref}, &ch); err != nil || ch.Spec.Adapter == "" {
		return
	}
	// Bounded like every chat step: a bus that accepts nothing must not hold
	// the reconcile that parks this conversation.
	nctx, cancel := context.WithTimeout(ctx, r.chatBudget())
	defer cancel()
	r.Ops.EnqueueMessage(nctx, &ch, conv, conv.ThreadFor(ref), channelscontract.Notice(
		"⏳ Queued for capacity — every agent slot is busy. This starts as soon as one frees up."))
}

// setPhase moves an open conversation between open phases. The phase was
// decided from the record this pass read at its start, so the write re-decides
// against the LATEST record: a close that landed during the pass is kept,
// because Closed is sticky until an explicit reopen. Without that, the pass
// wrote Idle over Closed and left ClosedAt stamped, so the threads were never
// archived (TestConsoleLifecycle/close_then_delete).
func (r *ConversationReconciler) setPhase(ctx context.Context, conv *state.ConversationRecord, phase string) error {
	if conv.Phase == phase {
		return nil
	}
	return state.Patch(ctx, r.Conversations, conv, func(c *state.ConversationRecord) {
		if c.Phase != state.PhaseClosed {
			c.Phase = phase
		}
	})
}

// evictIdleWorker evicts the longest-idle worker of pool p whose conversation
// has nothing queued — live is already scoped to p, so this can never evict a
// pod of the other pool (design D-3). It reports false when none can be
// evicted (every slot of this pool is held by a busy conversation) or the
// delete failed.
func (r *ConversationReconciler) evictIdleWorker(ctx context.Context, conv string, p pool, live []corev1.Pod) (types.UID, bool, error) {
	logger := log.FromContext(ctx)
	type cand struct {
		pod  corev1.Pod
		last time.Time
	}
	var cands []cand
	for i := range live {
		c, ok, err := r.conversationForPod(ctx, &live[i])
		if err != nil || !ok {
			continue
		}
		p := live[i]
		if !inputqueue.NeedsWorker(&c, inputqueue.Queued(ctx, r.Inputs, c.Name)) {
			last := c.CreatedAt
			if c.LastActivity != nil {
				last = *c.LastActivity
			}
			cands = append(cands, cand{p, last})
		}
	}
	if len(cands) == 0 {
		logger.Info("at the pool's active-conversation cap, all busy — pending",
			"conversation", conv, "pool", p, "cap", r.capFor(p))
		return "", false, nil
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].last.Before(cands[j].last) })
	logger.Info("evicting idle worker to make room", "pod", cands[0].pod.Name)
	if err := r.Delete(ctx, &cands[0].pod); err != nil && !apierrors.IsNotFound(err) {
		return "", false, err //nolint:wrapcheck // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	}
	return cands[0].pod.UID, true, nil
}

// MapRuntimePodToPending maps a freed capacity slot to the conversations that
// might take it: the oldest Pending ones OF THE DELETED POD'S OWN POOL, up to
// that pool's own ceiling (separate-member-slot-pool design D-4) — a freed
// member slot wakes pending members, never a pending conversation, and vice
// versa.
//
// Owns(&corev1.Pod{}) cannot do this — it routes a pod event to the pod's OWN
// conversation, which is precisely the conversation that no longer needs the
// slot. Without this watch a freed slot waits on the 30 s requeue backstop.
func (r *ConversationReconciler) MapRuntimePodToPending(ctx context.Context, obj client.Object) []reconcile.Request { //nolint:cyclop // moved unchanged by the manager-modulith file split, which the ratchet reads as new lines
	// The store is scoped to one namespace (design D-2), so a pod beside another
	// install's conversations has nothing to wake here.
	if obj != nil && obj.GetNamespace() != "" && obj.GetNamespace() != r.Namespaces.Conversations {
		return nil
	}
	p := poolConversations
	if obj != nil {
		p = r.poolOfID(ctx, obj.GetLabels()[kernel.LabelConversationID])
	}
	pending, err := r.Conversations.List(ctx, state.ByPhase, state.PhasePending)
	if err != nil {
		return nil
	}
	pending = slices.DeleteFunc(pending, func(c state.ConversationRecord) bool {
		return c.DeletionRequestedAt != nil || poolOf(c, nil) != p
	})
	sort.Slice(pending, func(i, j int) bool {
		if !pending[i].CreatedAt.Equal(pending[j].CreatedAt) {
			return pending[i].CreatedAt.Before(pending[j].CreatedAt)
		}
		return pending[i].Name < pending[j].Name
	})
	// One deletion frees one slot, but waking a few costs a no-op reconcile
	// each and covers the case where several exited at once. Each still makes
	// its own FIFO decision, so waking a younger one cannot let it jump ahead.
	n := r.capFor(p)
	if n < 1 {
		n = 1
	}
	if len(pending) > n {
		pending = pending[:n]
	}
	out := make([]reconcile.Request, 0, len(pending))
	for i := range pending {
		out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{
			Namespace: r.Namespaces.Conversations, Name: pending[i].Name,
		}})
	}
	return out
}
