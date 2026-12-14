package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// MCPToolsetSpec is a named, reusable list of tool patterns. It carries NO
// server definitions — those belong exclusively to MCPConfig CRs.
type MCPToolsetSpec struct {
	// Icon is how this MCPToolset is drawn — same grammar, length bound and
	// interface-metadata rule as `AgentCapabilitySpec.Icon`.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Icon string `json:"icon,omitempty"`
	// Tools this toolset grants: MCP namespaces ("mcp__victorialogs__*") or
	// built-in tool names ("Bash"). Any allowlist entry the runtime accepts is
	// legal; the patterns are opaque to the manager, which passes them through
	// exactly like the profile's allowedTools.
	// +kubebuilder:validation:MinItems=1
	Tools []string `json:"tools"`
}

// MCPToolsetStatus carries nothing about the toolset's own wiring — the
// patterns stay opaque strings handed to the runtime — only whether its
// spec.icon (entity-icons design D-11) was fetched. Added alongside D-11's
// icon-fetch trigger, on the same shape MCPConfigStatus already carries,
// since nothing before this change had anything to put here.
type MCPToolsetStatus struct {
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=mcpts
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// MCPToolset is a named tool allowlist referenced by Pipelines. Its wiring
// resolves nothing — the patterns are opaque strings handed to the
// runtime — so Status carries only the icon-fetch condition D-11 adds.
type MCPToolset struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   MCPToolsetSpec   `json:"spec,omitempty"`
	Status MCPToolsetStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// MCPToolsetList contains a list of MCPToolset.
type MCPToolsetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MCPToolset `json:"items"`
}

func init() {
	SchemeBuilder.Register(&MCPToolset{}, &MCPToolsetList{})
}
