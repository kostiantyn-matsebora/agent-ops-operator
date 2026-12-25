package iconsync

import (
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ConditionIconFetched is the one Condition entity-icons design D-11 adds to
// any object whose spec.icon names a reference the manager must fetch. An
// object naming an aops: reference or none at all never gains it — the
// Outcome it comes from reports Attempted=false for both, same as for a
// reference the library already holds.
const ConditionIconFetched = "IconFetched"

// Condition turns one Sync outcome into the Condition D-11 asks for ("either
// way the object's own Conditions gains one entry naming the failure"), or
// reports there is nothing to set at all.
func Condition(outcome Outcome) (metav1.Condition, bool) {
	if !outcome.Attempted {
		return metav1.Condition{}, false
	}
	if outcome.Failed {
		return metav1.Condition{
			Type: ConditionIconFetched, Status: metav1.ConditionFalse,
			Reason: "FetchFailed", Message: outcome.Message,
		}, true
	}
	return metav1.Condition{Type: ConditionIconFetched, Status: metav1.ConditionTrue, Reason: "Fetched"}, true
}

// ConditionEqual reports whether conds already carries want in full (status,
// reason and message) — extends a reconciler's own "did anything change"
// guard to the icon-fetch condition without duplicating that guard's own
// logic.
func ConditionEqual(conds []metav1.Condition, want metav1.Condition) bool {
	existing := apimeta.FindStatusCondition(conds, want.Type)
	if existing == nil {
		return false
	}
	return existing.Status == want.Status && existing.Reason == want.Reason && existing.Message == want.Message
}

// Changed reports whether applying outcome to conds would change anything —
// the "unattempted" side as much as the attempted one. An object whose
// spec.icon moves OFF a fetched reference (back to an aops: name, or cleared)
// must lose a previously set IconFetched condition, not keep reporting a
// failure (or a success) for a reference it no longer names; Condition's own
// (cond, false) for that case is silent by design, so the "did anything
// change" guard has to ask conds directly instead.
func Changed(conds []metav1.Condition, outcome Outcome) bool {
	cond, ok := Condition(outcome)
	if !ok {
		return apimeta.FindStatusCondition(conds, ConditionIconFetched) != nil
	}
	return !ConditionEqual(conds, cond)
}

// Apply sets or removes the IconFetched condition on conds for outcome — the
// one place both directions of Changed are actually carried out, so every
// reconciler's status patch clears a stale condition exactly when Changed
// said it would.
func Apply(conds *[]metav1.Condition, outcome Outcome) {
	if cond, ok := Condition(outcome); ok {
		apimeta.SetStatusCondition(conds, cond)
		return
	}
	apimeta.RemoveStatusCondition(conds, ConditionIconFetched)
}
