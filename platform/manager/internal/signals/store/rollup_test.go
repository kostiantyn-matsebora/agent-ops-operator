package store

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
)

// expectedRollup is the phase a pair of claimant states must roll up to.
func expectedRollup(a, b string) string {
	var routing, routed bool
	for _, s := range []string{a, b} {
		routing = routing || s == phase.ClaimantRouting
		routed = routed || s == phase.ClaimantRouted
	}
	switch {
	case routing && routed:
		return phase.PartiallyRouted
	case routing:
		return phase.Pending
	case routed:
		return phase.Routed
	}
	return phase.Failed
}

// SignalRollupPhase walks every pair of claimant states, as the API package's
// own RollupPhase test does for the type it mirrors.
func TestSignalRollupPhaseWalksEveryClaimantStateCombination(t *testing.T) {
	states := []string{phase.ClaimantRouting, phase.ClaimantRouted, phase.ClaimantFailed, phase.ClaimantSkipped}
	for _, a := range states {
		for _, b := range states {
			want := expectedRollup(a, b)
			got := SignalRollupPhase([]SignalClaimant{{Name: "a", State: a}, {Name: "b", State: b}})
			if got != want {
				t.Errorf("(%s,%s): phase %s, want %s", a, b, got, want)
			}
		}
	}
	if got := SignalRollupPhase(nil); got != phase.Pending {
		t.Errorf("no claimants: phase %s, want Pending", got)
	}
}
