package handler

import (
	"context"
	"fmt"
	"sync"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
)

// DefaultSignalRetryInterval is how soon a non-terminal Signal with a claimant
// still Routing is processed again.
const DefaultSignalRetryInterval = 30 * time.Second

// defaultOrderRetry is how soon a Signal that must wait its turn (an earlier
// message of its conversation is still in flight) looks again.
const defaultOrderRetry = time.Second

// Consumer is the Signal consumer pool and housekeeping: one pass over one
// Signal, idempotent end to end, so a pass interrupted by a crash or a leader
// change is simply repeated. It runs on the LEADER only (its trigger is a
// reconciler, gated by the controller manager's own election): the cooldown
// map and the activity log it works from are per-process state only the leader
// fills.
type Consumer struct {
	// Reader is the API server read path for the objects that stay Kubernetes
	// objects under any backend (the SignalSource, the Lease).
	Reader client.Reader
	// Namespace names the install's control namespace.
	Namespace string
	// Signals is the only way this handler reaches a Signal. It is read
	// straight from its source of truth, never a cache, so a requeued pass
	// cannot act on a status it already advanced.
	Signals state.Expiring[store.SignalRecord]
	// CooldownWindows and Receipts hold one source's cooldown window and
	// receipt counters, read and written through the store's own helpers over
	// Mutate.
	CooldownWindows state.Collection[store.CooldownWindow]
	Receipts        state.Collection[store.Received]
	// Cooldowns is the leader's per-source cooldown map.
	Cooldowns *domain.CooldownBook
	// Activity records the loud Failed/Dropped surfacing. Nil is inert.
	Activity *activity.Log
	// Peers reaches the modules this one asks.
	Peers Peers
	// Identity is the fallback for status.consumedBy when the leader Lease
	// cannot be read: this replica's own name.
	Identity string
	// Bounds are the retry deadline, the per-source cap and the TTLs.
	Bounds domain.Bounds
	// RetryInterval and OrderRetry override the requeue delays (tests).
	RetryInterval time.Duration
	OrderRetry    time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Kick enqueues another Signal's pass on the work queue. Nil is inert.
	Kick func(name string)

	mu   sync.Mutex
	held map[string]struct{} // (source, initiationId) keys a pass is working on
}

func (h *Consumer) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func orDuration(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

func (h *Consumer) retryInterval() time.Duration {
	return orDuration(h.RetryInterval, DefaultSignalRetryInterval)
}

func (h *Consumer) orderRetry() time.Duration {
	return orDuration(h.OrderRetry, defaultOrderRetry)
}

// signalPass is the record one Reconcile holds and the revision it was read
// at. Every write of the pass goes through write, which carries the revision it
// returns into the next one: a concurrent writer fails the pass with
// ErrConflict, and the work queue repeats it. There is no get-modify-update
// loop here on purpose — re-running a routing decision that already created a
// conversation is the failure the held revision prevents.
type signalPass struct {
	key state.Key
	rec store.SignalRecord
	rev state.Revision
}

// write persists the pass's record against the revision it holds.
func (h *Consumer) write(ctx context.Context, p *signalPass) error {
	rev, err := h.Signals.Update(ctx, p.key, p.rev, p.rec)
	if err != nil {
		return err
	}
	p.rev = rev
	return nil
}

// Reconcile is one pass over one Signal: housekeeping first (expiry, cap,
// retry deadline), then — in arrival order within its conversation — the
// consumer.
func (h *Consumer) Reconcile(ctx context.Context, c contract.ReconcileSignal) (contract.ReconcileResult, error) {
	key := state.Key(c.Name)
	rec, rev, err := h.Signals.Get(ctx, key)
	if err != nil {
		return contract.ReconcileResult{}, state.IgnoreNotFound(err)
	}
	p := &signalPass{key: key, rec: rec, rev: rev}
	if p.rec.Terminal() {
		return contract.ReconcileResult{}, h.reconcileTerminal(ctx, p)
	}
	res, err := h.reconcileLive(ctx, p)
	// One line per live pass: a signal that stalls shows up as the last pass
	// it had, with what it waited on, instead of as silence.
	log.FromContext(ctx).WithName("signal").Info("signal pass", "signal", string(key), "source", p.rec.SourceRef,
		"phase", p.rec.Phase, "attempts", p.rec.Attempts, "requeueAfter", res.RequeueAfter.String(), "error", errText(err))
	return res, err
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// reconcileTerminal is the expiry housekeeping: a terminal Signal carries the
// instant it removes itself, written in the update that made it terminal. One
// found without — written by an earlier build, or by a crash between the status
// write and the expiry write — is stamped here, measured from status.completedAt
// and never from creation. Nothing deletes it by hand: the store's own sweep
// does, once the instant passes.
func (h *Consumer) reconcileTerminal(ctx context.Context, p *signalPass) error {
	if !p.rec.StampExpiry(h.Bounds) {
		return nil
	}
	return state.IgnoreNotFound(h.write(ctx, p))
}

// reconcileLive handles a non-terminal Signal.
func (h *Consumer) reconcileLive(ctx context.Context, p *signalPass) (contract.ReconcileResult, error) {
	var src agentopsv1alpha1.SignalSource
	if err := h.Reader.Get(ctx, types.NamespacedName{Namespace: h.Namespace, Name: p.rec.SourceRef}, &src); err != nil {
		if apierrors.IsNotFound(err) {
			return contract.ReconcileResult{}, h.releaseOrphans(ctx, p.rec.SourceRef)
		}
		return contract.ReconcileResult{}, fmt.Errorf("read the SignalSource: %w", err)
	}
	if evicted, err := h.enforceSourceCap(ctx, p); err != nil || evicted {
		return contract.ReconcileResult{}, err
	}
	if first := p.rec.FirstAttemptAt; first != nil {
		if elapsed := h.now().Sub(*first); elapsed >= h.Bounds.Deadline() {
			return contract.ReconcileResult{}, h.exhaust(ctx, p, elapsed)
		}
	}
	return h.inOrder(ctx, p, &src)
}

// inOrder runs the consumer pass for the signal when it is the head of its
// conversation: messages of one conversation are processed one at a time, in
// arrival order; different conversations run in parallel (design D-3).
func (h *Consumer) inOrder(ctx context.Context, p *signalPass, src *agentopsv1alpha1.SignalSource) (contract.ReconcileResult, error) {
	key := p.rec.SourceRef + "\x00" + p.rec.InitiationID
	if !h.acquire(key) {
		return contract.ReconcileResult{RequeueAfter: h.orderRetry()}, nil
	}
	defer h.release(key)
	head, err := h.isHead(ctx, &p.rec)
	if err != nil {
		return contract.ReconcileResult{}, err
	}
	if !head {
		return contract.ReconcileResult{RequeueAfter: h.orderRetry()}, nil
	}
	return h.consume(ctx, p, src)
}

// acquire takes the in-process lock of one (source, initiationId) key. The
// work queue already guarantees one worker per Signal; this is the per-KEY
// exclusion on top, so a requeued Signal takes the same lock as a first pass.
func (h *Consumer) acquire(key string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil {
		h.held = map[string]struct{}{}
	}
	if _, busy := h.held[key]; busy {
		return false
	}
	h.held[key] = struct{}{}
	return true
}

func (h *Consumer) release(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.held, key)
}

// isHead reports whether sig is the earliest non-terminal Signal of its
// (source, initiationId).
func (h *Consumer) isHead(ctx context.Context, sig *store.SignalRecord) (bool, error) {
	// The store reads its source of truth, not a cache: an earlier message a
	// cache has not seen yet would otherwise be overtaken. The index returns at
	// most the per-source cap of live Signals, so the list stays small.
	live, err := h.Signals.List(ctx, store.SignalNonTerminalByInitiation, state.IndexValue(sig.SourceRef, sig.InitiationID))
	if err != nil {
		return false, fmt.Errorf("list signals of %s: %w", sig.InitiationID, err)
	}
	return domain.IsHead(sig, live), nil
}

// consumer is the leader's identity: the leader Lease's holderIdentity, which
// carries controller-runtime's own uniqueness suffix, falling back to this
// replica's name when the Lease cannot be read.
func (h *Consumer) consumer(ctx context.Context) string {
	var lease coordinationv1.Lease
	if err := h.Reader.Get(ctx, types.NamespacedName{Namespace: h.Namespace, Name: contract.LeaderLeaseName}, &lease); err == nil &&
		lease.Spec.HolderIdentity != nil && *lease.Spec.HolderIdentity != "" {
		return *lease.Spec.HolderIdentity
	}
	return h.Identity
}

// finishIfTerminal stamps the write that makes a phase terminal.
func (h *Consumer) finishIfTerminal(ctx context.Context, sig *store.SignalRecord) {
	if !sig.Terminal() || sig.CompletedAt != nil {
		return
	}
	sig.Finish(h.now(), h.consumer(ctx), h.Bounds)
}

// exhaust applies the retry deadline.
func (h *Consumer) exhaust(ctx context.Context, p *signalPass, elapsed time.Duration) error {
	sig := &p.rec
	reason := sig.Exhaust(elapsed, h.Bounds)
	h.finishIfTerminal(ctx, sig)
	if err := h.write(ctx, p); err != nil {
		return err
	}
	h.surface(ctx, sig, activity.CodeRetryExhausted, activity.CodeExhausted, reason)
	return nil
}

// surface makes a housekeeping end as loud as the unwired drop: a Dropped
// signal carries dropCode, a Failed one failCode; a Routed roll-up (some
// claimants routed, the rest failed) is logged only, as the Signal is not lost.
func (h *Consumer) surface(ctx context.Context, sig *store.SignalRecord, failCode, dropCode, detail string) {
	switch sig.Phase {
	case phase.Dropped:
		h.loud(ctx, sig, activity.KindSignalDropped, dropCode, detail)
	case phase.Failed:
		h.loud(ctx, sig, activity.KindSignalFailed, failCode, detail)
	default:
		log.FromContext(ctx).Info("signal housekeeping failed its unrouted claimants",
			"signal", sig.Name, "source", sig.SourceRef, "phase", sig.Phase, "detail", detail)
	}
}

// loud emits the activity event and the log line a Dropped (other than
// cooldown) or Failed Signal owes.
func (h *Consumer) loud(ctx context.Context, sig *store.SignalRecord, kind, code, detail string) {
	log.FromContext(ctx).Info("signal ended without a conversation",
		"signal", sig.Name, "source", sig.SourceRef, "initiationId", sig.InitiationID,
		"event", kind, "reason", code, "detail", detail)
	h.Activity.Emit(activity.Event{
		Kind:   kind,
		From:   activity.Node(activity.NodeSignalSource, sig.SourceRef),
		Status: activity.StatusError,
		Code:   code,
		Detail: detail + " (" + sig.InitiationID + ")",
	})
}

// enforceSourceCap holds the per-source cap on non-terminal Signals by
// evicting the OLDEST first. The eviction happens in the victim's OWN pass —
// the work queue is what keeps it from racing a consumer — so a pass that finds
// its source over the cap evicts itself when it is among the oldest, and
// kicks the others' passes otherwise. Reports whether sig itself was evicted.
func (h *Consumer) enforceSourceCap(ctx context.Context, p *signalPass) (bool, error) {
	sig := &p.rec
	others, err := h.Signals.List(ctx, store.SignalNonTerminalBySource, sig.SourceRef)
	if err != nil {
		return false, err
	}
	live := []*store.SignalRecord{sig}
	for i := range others {
		if others[i].Name != sig.Name {
			live = append(live, &others[i])
		}
	}
	limit := h.Bounds.Cap()
	evictedSelf := false
	for _, victim := range domain.Victims(live, limit) {
		if victim.Name != sig.Name {
			h.kick(victim.Name)
			continue
		}
		if err := h.evict(ctx, p, len(live), limit); err != nil {
			return false, err
		}
		evictedSelf = true
	}
	return evictedSelf, nil
}

func (h *Consumer) kick(name string) {
	if h.Kick != nil {
		h.Kick(name)
	}
}

// evict terminates sig to hold the per-source cap, counted and logged.
func (h *Consumer) evict(ctx context.Context, p *signalPass, live, limit int) error {
	sig := &p.rec
	sig.Evict()
	h.finishIfTerminal(ctx, sig)
	if err := h.write(ctx, p); err != nil {
		return err
	}
	log.FromContext(ctx).Info("evicted the oldest non-terminal signal of an over-cap source",
		"signal", sig.Name, "source", sig.SourceRef, "live", live, "limit", limit, "phase", sig.Phase)
	h.surface(ctx, sig, activity.CodeOverflow, activity.CodeOverflow, domain.OverflowReason)
	return nil
}
