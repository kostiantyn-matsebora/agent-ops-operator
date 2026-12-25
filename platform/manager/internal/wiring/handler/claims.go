package handler

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

// defaultBoundClaimSize is what a claim rendered for a named PersistentVolume
// requests when the binding says nothing.
//
// A claim binding to a pre-created volume gets that volume's capacity whatever
// it asks for, so this is a floor that lets the request be well-formed rather
// than a size anyone chose.
const defaultBoundClaimSize = "5Gi"

// conversationsNamespace is where ensureClaim renders: the configured value,
// or the Pipeline's own namespace when none was set — the single-namespace
// behaviour every pre-split caller already had.
func (h *Pipelines) conversationsNamespace(p *agentopsv1alpha1.Pipeline) string {
	if h.ConversationsNamespace != "" {
		return h.ConversationsNamespace
	}
	return p.Namespace
}

// ensureBoundClaims renders a claim for each binding that names a
// PersistentVolume, and NOTHING for a binding that names a claim — that claim
// already exists, which is what naming it means.
//
// IT NEVER CARRIES AN OWNERREF ON THE PIPELINE, and never deletes. Deleting a
// Pipeline must not delete the accumulated context of the conversations it
// started: storage is the one thing here whose loss cannot be repaired by
// reconciling again. The manager holds no `delete` verb on claims either, so
// this is guarded twice.
//
// It is IDEMPOTENT by existence rather than by patch. A claim's spec is
// immutable in the parts that matter, so re-reconciling an existing one has
// nothing to apply — and an operator who resized or relabelled it by hand keeps
// their edit.
func (h *Pipelines) ensureBoundClaims(ctx context.Context, p *agentopsv1alpha1.Pipeline,
	persistence *agentopsv1alpha1.PipelinePersistence) error {
	if persistence == nil {
		return nil
	}
	for _, b := range []struct {
		vol     runtimepod.Volume
		binding *agentopsv1alpha1.PersistenceBinding
	}{
		{runtimepod.VolumeContext, persistence.Context},
		{runtimepod.VolumeWorkspace, persistence.Workspace},
	} {
		if b.binding == nil || b.binding.VolumeName == "" {
			continue
		}
		if err := h.ensureClaim(ctx, p, b.vol, b.binding); err != nil {
			return fmt.Errorf("persistentvolumeclaim/%s: %w",
				runtimepod.PipelineClaimName(p.Name, b.vol), err)
		}
	}
	return nil
}

func (h *Pipelines) ensureClaim(ctx context.Context, p *agentopsv1alpha1.Pipeline,
	vol runtimepod.Volume, b *agentopsv1alpha1.PersistenceBinding) error {

	name := runtimepod.PipelineClaimName(p.Name, vol)
	ns := h.conversationsNamespace(p)
	var existing corev1.PersistentVolumeClaim
	err := h.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get claim %s/%s: %w", ns, name, err)
	}
	claim, err := boundClaim(p, vol, b, ns)
	if err != nil {
		return err
	}
	if err := h.Client.Create(ctx, claim); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create claim %s/%s: %w", ns, name, err)
	}
	return nil
}

// boundClaim renders the claim a PersistentVolume binding asks for.
func boundClaim(p *agentopsv1alpha1.Pipeline, vol runtimepod.Volume,
	b *agentopsv1alpha1.PersistenceBinding, namespace string) (*corev1.PersistentVolumeClaim, error) {

	size := b.Size
	if size == "" {
		size = defaultBoundClaimSize
	}
	qty, err := resource.ParseQuantity(size)
	if err != nil {
		return nil, fmt.Errorf("size %q: %w", size, err)
	}
	modes := b.AccessModes
	if len(modes) == 0 {
		// What concurrent conversations on one volume need. A pre-created
		// volume supporting less will refuse the bind and say so.
		modes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}
	}
	// THE EMPTY STORAGE CLASS IS THE POINT, and it is a POINTER because that is
	// the only way to render an explicit empty string. Omitting the field lets
	// admission inject the cluster's default StorageClass, which provisions a
	// second volume beside the one that was named and leaves the operator's
	// untouched — the exact failure this whole capability exists to fix.
	sc := b.StorageClassName
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      runtimepod.PipelineClaimName(p.Name, vol),
			Namespace: namespace,
			Labels: map[string]string{
				"app.kubernetes.io/name":        "agentops",
				"agentops.dev/pipeline":         p.Name,
				"agentops.dev/persisted-volume": string(vol),
			},
			Annotations: map[string]string{
				// The claim outlives the wiring that asked for it, deliberately,
				// and this is where the next reader finds out why.
				"agentops.dev/created-by": "pipeline/" + p.Name,
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      modes,
			VolumeName:       b.VolumeName,
			StorageClassName: &sc,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: qty},
			},
		},
	}, nil
}
