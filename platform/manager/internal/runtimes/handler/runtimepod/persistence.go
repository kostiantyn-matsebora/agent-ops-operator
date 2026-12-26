package runtimepod

import (
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
)

// ResolveClaim answers WHICH CLAIM one volume of one route resolves to. The rule
// is domain.ResolveClaim; this maps the Pipeline's binding onto it, so the
// CRD type stays out of the domain.
func ResolveClaim(pipelineName string, vol kernel.Volume,
	b *agentopsv1alpha1.PersistenceBinding, releaseDefault string) string {

	var binding *domain.ClaimBinding
	if b != nil {
		binding = &domain.ClaimBinding{ClaimName: b.ClaimName, VolumeName: b.VolumeName}
	}
	return domain.ResolveClaim(pipelineName, vol, binding, releaseDefault)
}

// ResolvePersistence resolves BOTH volumes of one route against the release
// defaults, returning the pair a Conversation snapshots.
//
// pipelineName is the ROUTE's own name, used only to derive a claim name for a
// binding that names a PersistentVolume — never the capability's, since two
// routes may share one capability's persistence declaration and must still
// resolve to two different claims. An empty pipelineName and a nil persistence
// is the case where nothing originated from wiring at all, and it takes the
// release defaults exactly as an unbound route does.
func ResolvePersistence(pipelineName string, persistence *agentopsv1alpha1.PipelinePersistence,
	defaults Config) (contextClaim, workspaceClaim string) {

	var ctxBinding, wsBinding *agentopsv1alpha1.PersistenceBinding
	if persistence != nil {
		ctxBinding, wsBinding = persistence.Context, persistence.Workspace
	}
	return ResolveClaim(pipelineName, kernel.VolumeContext, ctxBinding, defaults.ContextPVC),
		ResolveClaim(pipelineName, kernel.VolumeWorkspace, wsBinding, defaults.WorkspacePVC)
}
