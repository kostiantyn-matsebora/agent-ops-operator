package handler

import (
	"context"
	"fmt"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
	wiring "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
)

// outcome reports what a step did, for the caller to act on.
type outcome struct {
	// dropped is true when admission ended the Signal before fan-out; the phase
	// and reason are already on sig.
	dropped bool
	// wait is true while a claimant stays Routing (a machine signal at a full
	// backlog): the caller requeues the Signal with a delay.
	wait bool
	// firstRouted is true when routing moved the Signal from "no claimant
	// routed" to "at least one routed" — the moment the source's receivedTotal
	// moves, once per signal.
	firstRouted bool
	// rollback undoes the cooldown admission spent. The caller invokes it when
	// the status write recording the snapshot fails, so the repeated pass is
	// not suppressed by its own earlier attempt. Nil when nothing was spent.
	rollback func()
}

func (o outcome) undo() {
	if o.rollback != nil {
		o.rollback()
	}
}

// consume runs one consumer pass: the admission decision (when the claimant
// snapshot does not exist yet), then the routing of every claimant still
// Routing. Each step is recorded in its own status write, and the snapshot is
// written BEFORE anything is created: a repeated pass then skips admission, so
// the cooldown it spent cannot suppress the repeat.
func (h *Consumer) consume(ctx context.Context, p *signalPass, src *agentopsv1alpha1.SignalSource) (contract.ReconcileResult, error) {
	sig := &p.rec
	sig.StampAttempt(h.now())

	if len(sig.Claimants) == 0 {
		if dropped, err := h.admitAndRecord(ctx, p, src); err != nil || dropped {
			return contract.ReconcileResult{}, err
		}
	}
	return h.routeAndRecord(ctx, p, src)
}

// admitAndRecord makes the admission decision and persists it, reporting
// whether the signal ended Dropped.
func (h *Consumer) admitAndRecord(ctx context.Context, p *signalPass, src *agentopsv1alpha1.SignalSource) (dropped bool, err error) {
	sig := &p.rec
	res, err := h.admitStep(ctx, sig, src)
	if err != nil {
		// Persist the attempt even so: attempts and firstAttemptAt must
		// advance, or a poison Signal would never reach its retry deadline.
		_ = h.write(ctx, p)
		res.undo()
		return false, err
	}
	h.finishIfTerminal(ctx, sig)
	if err := h.write(ctx, p); err != nil {
		res.undo()
		return false, err
	}
	return res.dropped, nil
}

// admitStep makes the admission decisions and, when the signal is not dropped,
// snapshots the claimants onto it — exactly once.
func (h *Consumer) admitStep(ctx context.Context, sig *store.SignalRecord, source *agentopsv1alpha1.SignalSource) (outcome, error) {
	adm, err := h.admit(ctx, sig, source)
	res := outcome{rollback: adm.rollback}
	if err != nil {
		return res, err
	}
	if adm.dropped {
		res.dropped = true
		return res, nil
	}
	h.snapshot(sig, adm.claimants)
	return res, nil
}

// snapshot records the claimant set a Signal fans out to, exactly once.
func (h *Consumer) snapshot(sig *store.SignalRecord, claimants []wiring.Claimant) {
	out := make([]store.SignalClaimant, 0, len(claimants))
	for _, c := range claimants {
		out = append(out, domain.Claimed(c.Kind, c.Name))
		nodeKind := activity.NodePipeline
		if c.Kind == wiring.ClaimantCoordinator {
			nodeKind = activity.NodeCoordinator
		}
		h.Activity.Emit(activity.Event{
			Kind:     activity.KindSignalClaimed,
			From:     activity.Node(activity.NodeSignalSource, sig.SourceRef),
			To:       activity.Node(nodeKind, c.Name),
			Pipeline: c.Name,
			Detail:   "1 signal(s)",
		})
	}
	sig.Claimants = out
}

// routeAndRecord routes every claimant still Routing, persists the progress
// and does what the result owes: the receipt, the loud failure, the requeue.
func (h *Consumer) routeAndRecord(ctx context.Context, p *signalPass, src *agentopsv1alpha1.SignalSource) (contract.ReconcileResult, error) {
	sig := &p.rec
	res, procErr := h.route(ctx, sig)
	h.finishIfTerminal(ctx, sig)
	if err := h.write(ctx, p); err != nil {
		return contract.ReconcileResult{}, err
	}
	if procErr != nil {
		return contract.ReconcileResult{}, procErr
	}
	if res.firstRouted {
		if err := store.CountReceipt(ctx, h.Receipts, src.Name, time.Now()); err != nil {
			log.FromContext(ctx).Info("recording receipt on the signal source failed",
				"source", src.Name, "error", err.Error())
		}
	}
	if sig.Phase == phase.Failed {
		h.loud(ctx, sig, activity.KindSignalFailed, activity.CodeSkipped,
			"every claimant resolved without routing the signal")
	}
	if res.wait && !sig.Terminal() {
		return contract.ReconcileResult{RequeueAfter: h.retryInterval()}, nil
	}
	return contract.ReconcileResult{}, nil
}

// route attempts every claimant still Routing (and ONLY those) by equality
// reuse: a claimant that no longer exists is Skipped, a create the pending
// backlog refuses leaves that claimant Routing, anything else is Routed onto
// its conversation. status.phase is recomputed from the claimants. A non-nil
// error leaves sig's status as far as the pass got, so the caller persists the
// partial progress before retrying.
func (h *Consumer) route(ctx context.Context, sig *store.SignalRecord) (outcome, error) {
	var res outcome
	hadRouted := sig.HasClaimantState(phase.ClaimantRouted)
	err := h.routeClaimants(ctx, sig)
	sig.Phase = store.SignalRollupPhase(sig.Claimants)
	res.wait = sig.HasClaimantState(phase.ClaimantRouting)
	res.firstRouted = !hadRouted && sig.HasClaimantState(phase.ClaimantRouted)
	return res, err
}

// routeClaimants attempts every claimant still Routing: a claimant that no
// longer exists is Skipped, a refused create leaves it Routing, anything else
// is Routed onto its conversation. A terminal claimant is never touched.
func (h *Consumer) routeClaimants(ctx context.Context, sig *store.SignalRecord) error {
	for i := range sig.Claimants {
		c := &sig.Claimants[i]
		if c.State != phase.ClaimantRouting {
			continue
		}
		claimant, err := h.Peers.Claimant(ctx, c.Kind, c.Name)
		if err != nil {
			return fmt.Errorf("read claimant %s/%s: %w", c.Kind, c.Name, err)
		}
		if claimant == nil {
			c.State = phase.ClaimantSkipped
			c.Reason = "claimant no longer exists"
			continue
		}
		result, err := h.Peers.Originate(ctx, originating(sig), *claimant)
		if err != nil {
			return fmt.Errorf("route claimant %s/%s: %w", c.Kind, c.Name, err)
		}
		if result.Outcome == conversations.OutcomeRefusedFull {
			continue // backlog full: stays Routing, requeued with a delay
		}
		c.State = phase.ClaimantRouted
		c.ConversationRef = result.Conversation
	}
	return nil
}

// originating is the plain data of sig the conversations module needs to open
// or extend a conversation for it.
func originating(sig *store.SignalRecord) conversations.OriginatingSignal {
	return conversations.OriginatingSignal{
		Name: sig.Name, SourceRef: sig.SourceRef, InitiationID: sig.InitiationID,
		Kind: sig.Kind, Title: sig.Title, Severity: sig.Severity,
		Labels: sig.Labels, Reader: sig.Reader, Payload: sig.Payload,
	}
}
