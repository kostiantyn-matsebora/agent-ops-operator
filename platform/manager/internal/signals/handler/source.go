package handler

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/adapterkit"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
)

// Sources keeps the Served and Wired conditions current on every SignalSource.
// Every type needs a Ready SignalAdapter named by spec.adapter, or an
// adapter-reported Ready condition (hand-deployed adapters). Wiring is
// claim-only: sources route signals only while a Ready Pipeline or
// Coordinator claims them.
type Sources struct {
	Client client.Client
	// Signals and Cooldowns release a deleted source's signals and cooldown
	// window: the manager's own act on the deletion, so nothing depends on an
	// owner reference being honoured.
	Signals   state.Collection[store.SignalRecord]
	Cooldowns state.Collection[store.CooldownWindow]
	// Receipts removes the deleted source's receipt counters with it.
	Receipts state.Collection[store.Received]
	// IconSync fetches spec.icon when it names something to fetch. Nil in a
	// test building this handler without one — icon fetching is cosmetic.
	IconSync *iconsync.Syncer
	// Checks validates a source's config against its adapter's schema.
	Checks adapterkit.SchemaChecks
	// Peers asks the wiring module who claims a source.
	Peers Peers
}

// Reconcile sets Served on one SignalSource, or releases what a deleted one
// left behind.
func (h *Sources) Reconcile(ctx context.Context, c contract.ReconcileSignalSource) (contract.ReconcileResult, error) {
	key := types.NamespacedName{Namespace: c.Namespace, Name: c.Name}
	var src agentopsv1alpha1.SignalSource
	if err := h.Client.Get(ctx, key, &src); err != nil {
		if apierrors.IsNotFound(err) {
			releaser := &SourceReleaser{Signals: h.Signals, Cooldowns: h.Cooldowns, Receipts: h.Receipts, Live: LiveSignalSource(h.Client, c.Namespace)}
			return contract.ReconcileResult{}, releaser.Release(ctx, c.Name)
		}
		return contract.ReconcileResult{}, fmt.Errorf("read the SignalSource: %w", err)
	}
	return contract.ReconcileResult{}, h.syncConditions(ctx, &src)
}

// syncConditions writes the conditions a source's state calls for, and only
// when one of them moved.
func (h *Sources) syncConditions(ctx context.Context, src *agentopsv1alpha1.SignalSource) error {
	// the adapter CR is both the readiness source and the schema declarer
	adapter := h.adapter(ctx, src)

	cond := servedCondition(src, adapter)
	wired := h.wiredCondition(ctx, src)

	servedSame := servedMatches(src.Status.Conditions, cond)
	wiredSame := wiredMatches(src.Status.Conditions, wired)
	// advisory: never affects Served, Wired, or ingestion
	var configCond *metav1.Condition
	if adapter != nil {
		configCond = adapterkit.ValidateAgainstAdapter(adapter.Spec.ConfigSchema, src.Spec.Config, adapter.Name, h.Checks)
	}

	iconOutcome := h.IconSync.Sync(ctx, src.Spec.Icon)

	if servedSame && wiredSame && adapterkit.ConfigValidUnchanged(src.Status.Conditions, configCond) &&
		!iconsync.Changed(src.Status.Conditions, iconOutcome) {
		return nil
	}
	patch := client.MergeFrom(src.DeepCopy())
	apimeta.SetStatusCondition(&src.Status.Conditions, cond)
	apimeta.SetStatusCondition(&src.Status.Conditions, wired)
	adapterkit.ApplyConfigValid(&src.Status.Conditions, configCond)
	iconsync.Apply(&src.Status.Conditions, iconOutcome)
	return wrapErr("patch the SignalSource status", h.Client.Status().Patch(ctx, src, patch))
}

// servedMatches reports whether the stored Served condition already says what
// want says: same status, same reason.
func servedMatches(conds []metav1.Condition, want metav1.Condition) bool {
	existing := apimeta.FindStatusCondition(conds, want.Type)
	return existing != nil && existing.Status == want.Status && existing.Reason == want.Reason
}

// wiredMatches is servedMatches for Wired, whose message carries what it names.
func wiredMatches(conds []metav1.Condition, want metav1.Condition) bool {
	existing := apimeta.FindStatusCondition(conds, want.Type)
	return existing != nil && existing.Status == want.Status && existing.Message == want.Message
}

// servedCondition is the Served condition: no built-in signal types, so every
// type needs a serving adapter.
func servedCondition(src *agentopsv1alpha1.SignalSource, adapter *agentopsv1alpha1.SignalAdapter) metav1.Condition {
	cond := metav1.Condition{Type: adapterkit.ConditionServed, Status: metav1.ConditionFalse, Reason: "NoServingImplementation",
		Message: fmt.Sprintf("no Ready SignalAdapter named %q (hand-deployed adapters report per-source readiness on the Ready condition)", src.Spec.Adapter)}
	if adapter != nil && apimeta.IsStatusConditionTrue(adapter.Status.Conditions, adapterkit.ConditionReady) {
		cond.Status = metav1.ConditionTrue
		cond.Reason = "AdapterReady"
		cond.Message = fmt.Sprintf("served by SignalAdapter %q", adapter.Name)
	} else if c := apimeta.FindStatusCondition(src.Status.Conditions, "Ready"); c != nil && c.Status == metav1.ConditionTrue {
		// a hand-deployed adapter (no CR) proved itself via the status
		// contract — don't contradict it
		cond.Status = metav1.ConditionTrue
		cond.Reason = "AdapterReported"
		cond.Message = "an adapter reported this source Ready through the contract"
	}
	return cond
}

// wiredCondition is the Wired condition: a source routes signals only while a
// Ready Pipeline OR Coordinator lists it. The message names ALL of them, never
// just the first: a source several claimants watch fans each signal out to
// every one, so the COUNT is what an operator needs to predict behaviour —
// how many conversations one signal opens, and (on a chat source) whether a
// bare message is unambiguous or gets refused with the choices.
func (h *Sources) wiredCondition(ctx context.Context, src *agentopsv1alpha1.SignalSource) metav1.Condition {
	wired := metav1.Condition{Type: contract.ConditionWired, Status: metav1.ConditionFalse, Reason: "NoPipelineClaim",
		Message: "no Ready Pipeline or Coordinator references this source — signals are dropped until one does"}
	servers, err := h.Peers.ClaimantsOf(ctx, src.Name)
	if err != nil || len(servers) == 0 {
		return wired
	}
	names := make([]string, 0, len(servers))
	for i := range servers {
		names = append(names, strconv.Quote(servers[i].Name))
	}
	wired.Status = metav1.ConditionTrue
	wired.Reason = "PipelineClaim"
	wired.Message = fmt.Sprintf("wired by %d claimant(s): %s — each opens its own conversation per signal",
		len(names), strings.Join(names, ", "))
	return wired
}

// adapter resolves the SignalAdapter the source names in spec.adapter — the
// adapter CR's NAME is the routing key. nil when none exists.
func (h *Sources) adapter(ctx context.Context, src *agentopsv1alpha1.SignalSource) *agentopsv1alpha1.SignalAdapter {
	var a agentopsv1alpha1.SignalAdapter
	if err := h.Client.Get(ctx, types.NamespacedName{Namespace: src.Namespace, Name: src.Spec.Adapter}, &a); err != nil {
		return nil
	}
	return &a
}
