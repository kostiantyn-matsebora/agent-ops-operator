// Package phase is the vocabulary and the roll-up rule of a Signal's
// progress: its phases, each claimant's state and kind, and the one pure
// function a phase is derived by. It names plain strings, so the record that
// carries them (store) and the code that decides them agree on one definition.
package phase

// Signal phases, mirroring api/v1alpha1.SignalPhase. An absent phase reads as
// Pending.
const (
	Pending         = "Pending"
	Routed          = "Routed"
	PartiallyRouted = "PartiallyRouted"
	Dropped         = "Dropped"
	Failed          = "Failed"
)

// Claimant states, mirroring api/v1alpha1.ClaimantState.
const (
	ClaimantRouting = "Routing"
	ClaimantRouted  = "Routed"
	ClaimantFailed  = "Failed"
	ClaimantSkipped = "Skipped"
)

// Claimant kinds, mirroring api/v1alpha1.ClaimantKind.
const (
	ClaimantKindPipeline    = "Pipeline"
	ClaimantKindCoordinator = "Coordinator"
)

// Terminal reports whether a Signal phase is final: Routed, Dropped or
// Failed. Pending, PartiallyRouted and the absent phase are not.
func Terminal(phase string) bool {
	switch phase {
	case Routed, Dropped, Failed:
		return true
	default:
		return false
	}
}

// Rollup derives a signal's phase from its claimants' states alone — the pure
// function a signal's phase is always written FROM, never independently. It
// mirrors api/v1alpha1.RollupPhase, which the Signal CRD's own documentation
// names.
//
// It does NOT decide Dropped: a drop happens strictly before any claimant
// exists, so the caller sets that phase directly.
func Rollup(claimantStates []string) string {
	if len(claimantStates) == 0 {
		return Pending
	}
	var anyRouting, anyRouted bool
	for _, s := range claimantStates {
		switch s {
		case ClaimantRouting:
			anyRouting = true
		case ClaimantRouted:
			anyRouted = true
		}
	}
	switch {
	case anyRouting && anyRouted:
		return PartiallyRouted
	case anyRouting:
		return Pending
	case anyRouted:
		return Routed
	default:
		return Failed
	}
}
