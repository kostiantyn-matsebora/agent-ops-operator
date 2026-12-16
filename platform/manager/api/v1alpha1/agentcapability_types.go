package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AgentCapabilitySpec is WHAT AN AGENT MAY DO AND UNDER WHOSE IDENTITY — the six
// fields `PipelineSpec` used to carry alone, extracted so a Pipeline and a
// Coordinator can share ONE capability rather than each restating it.
//
// It carries no subscription (no signal sources, no channels) and no
// coordination fields (no `agents[]`, no limits): those are what a Pipeline or
// a Coordinator adds around it. An AgentCapability nothing wires is inert —
// unwired is the ordinary state of one that exists only to be REFERENCED.
type AgentCapabilitySpec struct {
	// Icon is how this object is RECOGNISED in a list of them. On a Pipeline or
	// a Coordinator it is that route's own icon, and on a standalone
	// AgentCapability it is that capability's own. It is one of `aops:<name>`
	// (the built-in set), `mdi:<name>` (a public icon set), an image URL or an
	// emoji. Optional, and purely how the name is presented.
	//
	// A REFERENCE, not an image. Four forms, and the manager tells them apart
	// not at all — it publishes the string and interprets it no further:
	//
	//	aops:kubernetes            the built-in set, shipped inside each surface
	//	mdi:kubernetes             a named icon from a public set
	//	https://example/logo.svg   your own, by URL
	//	🔎                         an emoji, drawable by anything
	//
	// WHAT A SURFACE CAN DRAW IS THE SURFACE'S BUSINESS. `aops:` and an emoji
	// work everywhere, because every adapter ships the first and every
	// transport can print the second. Telegram can draw neither a URL nor a
	// named set — a command menu takes no image — so it renders what it can and
	// omits the rest. Nothing fails over an icon.
	//
	// Prefer `aops:` for anything shipped: it needs no network, survives an
	// air-gapped install, and is the only form guaranteed on every surface.
	//
	// It is INTERFACE METADATA, not wiring, and it does not weaken the rule
	// that this CR carries the wiring exclusively: nothing routes on it, no
	// condition reads it, and removing it changes where not one signal goes.
	// Same category as `ChannelAdapter.spec.configSchema`.
	//
	// It lives HERE, not on the profile, so a Pipeline or a Coordinator gets
	// it for free through this struct's existing inline embedding — the same
	// way each already gets `profileRef`, `runtimeRef` and the rest. A second,
	// directly-declared `Icon` on `PipelineSpec` or `CoordinatorSpec` would
	// collide with this one on the wire: both map to the same `icon` JSON key,
	// and `controller-gen` does not apply Go's shallower-field-wins shadowing
	// rule when it merges an embedded struct's schema into the host's, so it
	// produces one `allOf`-duplicated, wrong-description property instead of
	// two. One declaration, shared by promotion, is the only form that avoids
	// it.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Icon string `json:"icon,omitempty"`
	// ProfileRef: the agent this capability answers as. Optional on the
	// struct because a Pipeline embedding this inline may instead name a
	// `capabilityRef` for the whole capability — CEL cannot express "one of"
	// across an embedded struct, so the two-refs-or-neither check is a Ready
	// condition on the EMBEDDING kind, not admission here.
	// +optional
	ProfileRef *ObjectRef `json:"profileRef,omitempty"`
	// RuntimeRef selects the AgentRuntime executing this capability's
	// conversations. Absent, the AgentRuntime named "default" — the one the
	// parent chart renders — then the manager's bootstrap configuration.
	//
	// IT REPLACES `AgentProfile.spec.runtimeRef`, which is deprecated. An
	// AgentRuntime carries the ServiceAccount an agent runs as, so selecting
	// one is selecting the agent's power in the cluster — and that is a
	// capability decision, made beside the tools and servers the same
	// capability grants, not an attribute of the prompts an agent is written
	// with.
	//
	// The CONVERSATION snapshots the resolved name at creation, so editing
	// this field re-wires only conversations created afterwards. The
	// referenced CR's CONTENT — image, idle TTL, volumes — is re-read at
	// every pod build, so fixing a runtime heals conversations already
	// running.
	// +optional
	RuntimeRef *ObjectRef `json:"runtimeRef,omitempty"`
	// ServiceAccountName is the identity the runtime executes under,
	// OVERRIDING the AgentRuntime's own `serviceAccountName`. Absent, the
	// runtime's — which the chart still defaults to `agentops-runtime`.
	//
	// NAMING IS NOT CREATING. No reconciler creates a ServiceAccount, and
	// nothing here validates that one exists or that its RBAC is sufficient:
	// who may create an account and what it is bound to stays an EXTERNAL
	// grant, the same posture adapters already have. A name nothing backs
	// fails at pod admission, naming the account.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	// Toolsets binds MCPToolset CRs contributing to the allowlist of this
	// capability's conversations, plus the mode composing them with what the
	// AGENT'S OWN DEFINITION declares (merge unions, overwrite replaces).
	// +optional
	Toolsets *ToolsetBinding `json:"toolsets,omitempty"`
	// MCPConfigs binds MCPConfig CRs supplying this capability's MCP servers,
	// overlaid per server key in ref order (later wins). No mode: an agent
	// definition declares no servers, so there is nothing to compose against.
	// +optional
	MCPConfigs *ToolingBinding `json:"mcpConfigs,omitempty"`
	// Persistence declares WHERE this capability's conversations keep their
	// state — the CONTEXT volume and the WORKSPACE volume, independently.
	//
	// PRECEDENCE, and no other order:
	//
	//	<embedding kind>.persistence.<volume> -> the chart's release default -> ephemeral
	//
	// The CONVERSATION snapshots the RESOLVED claim at creation, so editing
	// this field re-wires only conversations created afterwards. Nothing
	// reads a Pipeline or Coordinator at pod-build time.
	// +optional
	Persistence *PipelinePersistence `json:"persistence,omitempty"`
	// Repositories lists every repository this capability's conversations
	// check out — the SAME shape and resolution rule
	// AgentProfileSpec.Repositories carries: a non-empty list here REPLACES
	// the profile's, never merging (multi-repo-workspace).
	// +listType=map
	// +listMapKey=name
	// +optional
	Repositories []RepositoryEntry `json:"repositories,omitempty"`
	// AgentFile names the agent definition file by its location, taking
	// precedence over both the profile's AgentFile and its Agent name form
	// when set. Travels with Repositories: declaring none here, while
	// Repositories replaces the profile's list, leaves the conversation
	// with no agent file — it never inherits the profile's.
	// +optional
	AgentFile *AgentFileRef `json:"agentFile,omitempty"`
	// WorkingDir names a Repositories entry this capability's conversations
	// start in, instead of the workspace root — same rule as
	// AgentProfileSpec.WorkingDir.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	WorkingDir string `json:"workingDir,omitempty"`
	// MaxTurnsPerRun is the ceiling on the model turns of ONE run of this
	// capability's conversations. A run is one signal or one message: a
	// conversation that a person keeps answering gets a fresh count each time.
	//
	// A HARD ceiling, unlike `AgentProfile.spec.maxTurns`, which only runtimes
	// that honour it enforce. A run that reaches it stops and is reported
	// failed, saying so. Absent means the manager imposes none.
	//
	// The CONVERSATION snapshots it at creation as `spec.turnLimit`, so editing
	// this field re-wires only conversations created afterwards. On a
	// Coordinator's member, a Coordinator's `limits.maxMemberTurns` also
	// applies, and the lower of the two wins.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxTurnsPerRun int32 `json:"maxTurnsPerRun,omitempty"`
}

// ProfileName returns the referenced profile's name, or empty when this
// capability names none — a nil-safe convenience for display and comparison
// call sites that need a string, never a substitute for
// dispatch.ResolveCapability where the capability may live behind a
// `capabilityRef` instead of being inlined.
func (s AgentCapabilitySpec) ProfileName() string {
	if s.ProfileRef == nil {
		return ""
	}
	return s.ProfileRef.Name
}

// AgentCapabilityStatus reports whether every reference this capability names
// resolves.
type AgentCapabilityStatus struct {
	// Conditions: Ready (every named reference resolves).
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Profile",type=string,JSONPath=`.spec.profileRef.name`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// AgentCapability is a NAMED CAPABILITY — a profile, a runtime, an identity,
// tools and MCP servers, and where its conversations persist — declared once
// and REFERENCED from a Pipeline's or a Coordinator's `capabilityRef`, as an
// alternative to inlining the same six fields on each.
//
// It carries no wiring of its own: no signal sources, no channels. An
// AgentCapability nothing references is inert, exactly as an unwired Channel
// or SignalSource is — that is the ordinary state of one meant to be shared.
type AgentCapability struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AgentCapabilitySpec   `json:"spec,omitempty"`
	Status AgentCapabilityStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// AgentCapabilityList contains a list of AgentCapability.
type AgentCapabilityList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentCapability `json:"items"`
}

func init() {
	SchemeBuilder.Register(&AgentCapability{}, &AgentCapabilityList{})
}
