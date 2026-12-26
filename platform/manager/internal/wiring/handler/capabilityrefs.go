package handler

import (
	"context"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/capability"
)

// MissingCapabilityRefs checks every reference an AgentCapabilitySpec names
// for existence, returning one string per missing one. SHARED between the
// Pipeline reconciler (validating its own inline capability, or the
// AgentCapability its capabilityRef names), the AgentCapability reconciler and
// the Coordinator's — one validator, so they can never drift on what "the
// capability's refs resolve" means.
//
// The rule is wiring/domain/capability's; this reads the spec and asks the
// cluster.
func MissingCapabilityRefs(ctx context.Context, c client.Reader, namespace string,
	spec agentopsv1alpha1.AgentCapabilitySpec) []string {

	return capability.Missing(capabilityRefs(spec), existsIn(ctx, c, namespace))
}

// capabilityRefs reads the names a spec references.
func capabilityRefs(spec agentopsv1alpha1.AgentCapabilitySpec) capability.Refs {
	var refs capability.Refs
	if spec.ProfileRef != nil {
		refs.Profile = spec.ProfileRef.Name
	}
	if spec.RuntimeRef != nil {
		refs.Runtime = spec.RuntimeRef.Name
	}
	if spec.Toolsets != nil {
		refs.Toolsets = refNames(spec.Toolsets.Refs)
	}
	if spec.MCPConfigs != nil {
		refs.MCPConfigs = refNames(spec.MCPConfigs.Refs)
	}
	return refs
}

func refNames(refs []agentopsv1alpha1.ObjectRef) []string {
	names := make([]string, 0, len(refs))
	for _, ref := range refs {
		names = append(names, ref.Name)
	}
	return names
}

// existsIn answers capability.Exists from the cluster. The CRs' content is
// resolved at use time, so Ready checks existence, nothing else. A kind this
// package does not know is reported missing rather than guessed at.
func existsIn(ctx context.Context, c client.Reader, namespace string) capability.Exists {
	return func(kind capability.Kind, name string) bool {
		obj, known := objectOf(kind)
		return known && c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, obj) == nil
	}
}

func objectOf(kind capability.Kind) (obj client.Object, known bool) {
	switch kind {
	case capability.Profile:
		return &agentopsv1alpha1.AgentProfile{}, true
	case capability.Runtime:
		return &agentopsv1alpha1.AgentRuntime{}, true
	case capability.Toolset:
		return &agentopsv1alpha1.MCPToolset{}, true
	case capability.MCPConfig:
		return &agentopsv1alpha1.MCPConfig{}, true
	}
	return nil, false
}
