package domain

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"

// ClaimBinding is what one volume of a route declares: an existing claim to
// mount as named, or a PersistentVolume the manager renders a claim on.
type ClaimBinding struct {
	ClaimName  string
	VolumeName string
}

// ResolveClaim answers WHICH CLAIM one volume of one route resolves to, and it
// is the only function that answers it.
//
// THE CHAIN, and no other order:
//
//	pipeline.spec.persistence.<vol>  ->  releaseDefault  ->  "" (ephemeral)
//
// THE RUNTIME IS IN NO PART OF IT. An AgentRuntime declares neither volume, so
// there is nothing of a runtime's to fall through to — which is the whole point
// of the move: two Pipelines sharing one runtime resolve differently.
//
// releaseDefault is the chart's release-wide claim as it reaches the manager in
// its bootstrap configuration — the chart's own claim, an `existingClaim` an
// operator named, or empty where persistence is off. The manager does not know
// which of those it is looking at and does not need to: all three are already a
// claim name by the time they arrive.
//
// Called at conversation CREATION to write the snapshot, and by anything
// DISPLAYING a route's storage. Two callers computing this separately is two
// answers to "where does this route persist", differing at the moment it
// matters.
func ResolveClaim(pipelineName string, vol kernel.Volume, b *ClaimBinding, releaseDefault string) string {
	if b != nil {
		// A claim that already exists is mounted as named — nothing is created.
		if b.ClaimName != "" {
			return b.ClaimName
		}
		// A VOLUME is not mountable. The manager renders the claim on it, under
		// the derived name, and that name is what the conversation freezes.
		if b.VolumeName != "" && pipelineName != "" {
			return kernel.PipelineClaimName(pipelineName, vol)
		}
	}
	return releaseDefault
}
