package kernel

import "encoding/json"

// Ref is an ObjectRef as it appears in specs.
type Ref struct {
	Name string `json:"name"`
}

// PipelineSpec is the console's read of Pipeline.spec.
//
// ProfileRef/RuntimeRef/Toolsets/MCPConfigs are the INLINE capability fields —
// populated only when CapabilityRef is absent, mutually exclusive per the CRD's
// own CEL rule (design D-A). A Pipeline naming CapabilityRef carries none of
// them, and the graph draws one "capability" edge to the AgentCapability
// instead of drawing these directly — see capabilityFrom.
type PipelineSpec struct {
	// Icon is NOT decoded here — iconOf (configapi.go) reads `spec.icon`
	// kind-blind, for every authored kind alike, so it has its own minimal
	// shape rather than riding on this one.
	SignalSourceRefs []Ref `json:"signalSourceRefs,omitempty"`
	ChannelRefs      []Ref `json:"channelRefs,omitempty"`
	// CapabilityRef names an AgentCapability INSTEAD of inlining the fields
	// below.
	CapabilityRef *Ref `json:"capabilityRef,omitempty"`
	ProfileRef    Ref  `json:"profileRef"`
	RuntimeRef    *Ref `json:"runtimeRef,omitempty"`
	Toolsets      *struct {
		Mode string `json:"mode,omitempty"`
		Refs []Ref  `json:"refs,omitempty"`
	} `json:"toolsets,omitempty"`
	MCPConfigs *struct {
		Refs []Ref `json:"refs,omitempty"`
	} `json:"mcpConfigs,omitempty"`
}

// AgentCapabilitySpec is the console's read of AgentCapability.spec — the same
// four capability fields a Pipeline or Coordinator may inline instead,
// decoded standalone here and via the two owners' own inline fields.
type AgentCapabilitySpec struct {
	ProfileRef Ref  `json:"profileRef,omitempty"`
	RuntimeRef *Ref `json:"runtimeRef,omitempty"`
	// Toolsets carries the same shape as PipelineSpec.Toolsets (Mode included,
	// even though the graph never draws it) so the two anonymous struct types
	// stay identical and a Pipeline's inline fields convert with no copying.
	Toolsets *struct {
		Mode string `json:"mode,omitempty"`
		Refs []Ref  `json:"refs,omitempty"`
	} `json:"toolsets,omitempty"`
	MCPConfigs *struct {
		Refs []Ref `json:"refs,omitempty"`
	} `json:"mcpConfigs,omitempty"`
}

// CoordinatorAgentEntry is the console's read of one Coordinator.spec.agents[]
// entry — exactly one of the two refs, per the CRD's own CEL rule.
type CoordinatorAgentEntry struct {
	Name           string `json:"name"`
	CapabilityRef  *Ref   `json:"capabilityRef,omitempty"`
	CoordinatorRef *Ref   `json:"coordinatorRef,omitempty"`
}

// CoordinatorSpec is the console's read of Coordinator.spec. The embedded
// AgentCapabilitySpec is the coordinating agent's OWN capability, inline —
// mutually exclusive with AgentRef, exactly as on a Pipeline.
type CoordinatorSpec struct {
	AgentCapabilitySpec
	AgentRef         *Ref                    `json:"capabilityRef,omitempty"`
	SignalSourceRefs []Ref                   `json:"signalSourceRefs,omitempty"`
	ChannelRefs      []Ref                   `json:"channelRefs,omitempty"`
	Agents           []CoordinatorAgentEntry `json:"agents,omitempty"`
}

// ServedSpec is the shared shape of Channel.spec and SignalSource.spec as far
// as the graph cares: which adapter implementation serves it.
type ServedSpec struct {
	Adapter string `json:"adapter,omitempty"`
}

// AdapterSpec is the console's read of ChannelAdapter.spec and
// SignalAdapter.spec: the implementation's image, whose process serves it,
// and the systems outside the install it declares it faces.
type AdapterSpec struct {
	Image    string `json:"image,omitempty"`
	ServedBy *struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"servedBy,omitempty"`
	Externals []ExternalRef `json:"externals,omitempty"`
}

// ExternalRef is one system outside the install an adapter declares it faces,
// VERBATIM from the adapter CR. Metadata: nothing is verified or granted from
// it, and an adapter declaring none is drawn facing nothing.
type ExternalRef struct {
	Name string `json:"name"`
	// Kind is sender (pushes to the adapter), api (called by the adapter) or
	// kubernetes (the cluster's own API).
	Kind string `json:"kind"`
}

// RuntimeSpec is the console's read of AgentRuntime.spec.
type RuntimeSpec struct {
	Image string `json:"image,omitempty"`
}

// SignalSpec is the console's read of Signal.spec — the listing columns only.
// The per-claimant detail is rendered client-side from the full object the
// detail view already carries (`Detail.Object.Status`, passed through
// verbatim), never recomputed here.
type SignalSpec struct {
	SourceRef    Ref    `json:"sourceRef"`
	InitiationID string `json:"initiationId"`
}

// SignalStatus is the console's read of Signal.status — the roll-up phase and
// its drop reason, for the listing column and the summary line.
type SignalStatus struct {
	Phase  string `json:"phase,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ProfileSpec is the console's read of AgentProfile.spec (identity only —
// profiles carry no capabilities, so there is nothing else here to draw).
type ProfileSpec struct {
	RuntimeRef Ref `json:"runtimeRef,omitempty"`
	Repository *struct {
		URL string `json:"url,omitempty"`
		Ref string `json:"ref,omitempty"`
	} `json:"repository,omitempty"`
}

// Decode reads a spec or status blob into T; an empty or malformed blob yields
// the zero value, since "reports nothing" is an answer, not an error.
func Decode[T any](raw json.RawMessage) T {
	var v T
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &v)
	}
	return v
}

// Health is a node's rendered state, derived from conditions alone.
type Health string

const (
	// HealthOK: every condition the kind reports that the console reads is True.
	HealthOK Health = "ok"
	// HealthBad: at least one such condition is False.
	HealthBad Health = "bad"
	// HealthUnknown: the kind DOES report health, but has not yet — a fresh
	// object, or a reconciler that has not run. Worth looking at.
	HealthUnknown Health = "unknown"
	// HealthNone: the kind asserts no health at all, so there is nothing to
	// wait for. Distinct from unknown on purpose: AgentProfile and AgentRuntime
	// have a conditions field that nothing writes, and rendering them as
	// perpetually "unknown" would put a pending-looking node on every graph
	// forever.
	HealthNone Health = "none"
)

// healthConditions are the condition types the console reads, per node kind.
// Only these; a condition nobody lists here never colors a node.
//
// A kind absent from this map reports nothing (HealthNone). Keep it that way:
// listing a condition type no reconciler writes manufactures a permanent
// warning out of nothing.
var healthConditions = map[string][]string{ //nolint:gochecknoglobals // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	KindPipelines:         {"Ready"},
	KindChannels:          {"Served"},
	KindSignalSources:     {"Served", "Wired"},
	KindChannelAdapters:   {"Ready"},
	KindSignalAdapters:    {"Ready"},
	KindAgentCapabilities: {"Ready"},
	KindCoordinators:      {"Ready"},
}

// HealthOf reads the conditions the console cares about for a kind.
func HealthOf(obj *Object) (Health, string, string) {
	types := healthConditions[obj.Kind]
	if len(types) == 0 {
		return HealthNone, "", ""
	}
	seen := 0
	for _, t := range types {
		c := obj.Condition(t)
		if c == nil {
			continue
		}
		seen++
		if c.Status != "True" {
			return HealthBad, c.Reason, c.Message
		}
	}
	if seen == 0 {
		return HealthUnknown, "", ""
	}
	return HealthOK, "", ""
}

// iconSpec is the one field every authored kind's spec may carry, decoded the
// same way regardless of kind. A kind whose spec has no `icon` key decodes to
// "", which IS the "send absent as absent" behaviour: there is no kind switch to
// keep in step as a kind gains the field.
type iconSpec struct {
	Icon string `json:"icon,omitempty"`
}

// IconOf is an object's declared icon reference, verbatim, for ANY kind. Empty
// means the object declares none; the console never substitutes the kind
// default, which is the drawing surface's job.
func IconOf(o *Object) string {
	return Decode[iconSpec](o.Spec).Icon
}
