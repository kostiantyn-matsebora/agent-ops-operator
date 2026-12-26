package domain

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
)

// InventoryRow projects one object into the row a listing shows.
//
// Factored out because the STREAM sends it too: a delta carries the row the
// snapshot would have served, so a browser holding that listing writes it
// straight in. Two implementations of this projection would be two answers to
// "what does this object look like in a list", and the day they disagree is the
// day a live row and a re-fetched row show different things.
func InventoryRow(o *kernel.Object, findings int) contract.InventoryRow {
	h, _, _ := kernel.HealthOf(o)
	return contract.InventoryRow{
		Name: o.Metadata.Name, Icon: kernel.IconOf(o), UID: o.Metadata.UID,
		Created: o.Metadata.CreationTimestamp,
		Labels:  o.Metadata.Labels, Annotations: o.Metadata.Annotations,
		Health: h, Conditions: o.Conditions(), Summary: summaryLine(o),
		Columns: kindColumns(o), Findings: findings,
	}
}

// kindColumns is the per-kind column set. Purpose-built on purpose: a Pipeline
// row shows profile/sources/channels; a Channel row shows adapter and served
// state.
func kindColumns(o *kernel.Object) map[string]string { //nolint:cyclop,funlen,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	cols := map[string]string{}
	switch o.Kind {
	case kernel.KindPipelines:
		spec := kernel.Decode[kernel.PipelineSpec](o.Spec)
		cols["sources"] = joinRefs(spec.SignalSourceRefs)
		cols[kernel.KindChannels] = joinRefs(spec.ChannelRefs)
		if spec.CapabilityRef != nil {
			cols["capability"] = spec.CapabilityRef.Name
			break
		}
		cols["profile"] = spec.ProfileRef.Name
		if spec.Toolsets != nil {
			cols["toolsets"] = joinRefs(spec.Toolsets.Refs)
			cols["toolsMode"] = spec.Toolsets.Mode
		}
		if spec.MCPConfigs != nil {
			cols["mcpConfigs"] = joinRefs(spec.MCPConfigs.Refs)
		}
	case kernel.KindChannels, kernel.KindSignalSources:
		cols["adapter"] = kernel.Decode[kernel.ServedSpec](o.Spec).Adapter
		if c := o.Condition("Served"); c != nil {
			cols["served"] = c.Status
		}
		if c := o.Condition("Wired"); c != nil {
			cols["wired"] = c.Status
		}
	case kernel.KindAgentProfiles:
		spec := kernel.Decode[kernel.ProfileSpec](o.Spec)
		cols["runtime"] = spec.RuntimeRef.Name
		if spec.Repository != nil {
			cols["repository"] = spec.Repository.URL
		}
	case kernel.KindChannelAdapters, kernel.KindSignalAdapters:
		var spec struct {
			Image    string `json:"image,omitempty"`
			ServedBy *struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"servedBy,omitempty"`
		}
		_ = json.Unmarshal(o.Spec, &spec)
		cols["image"] = spec.Image
		if spec.ServedBy != nil {
			cols["servedBy"] = spec.ServedBy.Kind + "/" + spec.ServedBy.Name
		}
	case kernel.KindAgentRuntimes:
		var spec struct {
			Image string `json:"image,omitempty"`
		}
		_ = json.Unmarshal(o.Spec, &spec)
		cols["image"] = spec.Image
	case kernel.KindMCPToolsets:
		var spec struct {
			Tools []string `json:"tools,omitempty"`
		}
		_ = json.Unmarshal(o.Spec, &spec)
		cols["tools"] = strings.Join(spec.Tools, ", ")
	case kernel.KindMCPConfigs:
		var spec struct {
			Servers map[string]json.RawMessage `json:"servers,omitempty"`
		}
		_ = json.Unmarshal(o.Spec, &spec)
		keys := make([]string, 0, len(spec.Servers))
		for k := range spec.Servers {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		cols["servers"] = strings.Join(keys, ", ")
	case kernel.KindSignals:
		spec := kernel.Decode[kernel.SignalSpec](o.Spec)
		status := kernel.Decode[kernel.SignalStatus](o.Status)
		cols["source"] = spec.SourceRef.Name
		cols["initiationId"] = spec.InitiationID
		cols["phase"] = status.Phase
		if status.Reason != "" {
			cols["reason"] = status.Reason
		}
	case kernel.KindConversations:
		v := kernel.ConversationView(o)
		cols["phase"] = v.Status.Phase
		cols["profile"] = v.Spec.ProfileRef.Name
		if v.Spec.CoordinatorRef != nil {
			cols["coordinator"] = v.Spec.CoordinatorRef.Name
		}
		if v.Spec.CausedBy != nil {
			cols["causedBy"] = v.Spec.CausedBy.Parent
		}
	case kernel.KindAgentCapabilities:
		spec := kernel.Decode[kernel.AgentCapabilitySpec](o.Spec)
		cols["profile"] = spec.ProfileRef.Name
		if spec.RuntimeRef != nil {
			cols["runtime"] = spec.RuntimeRef.Name
		}
		if spec.Toolsets != nil {
			cols["toolsets"] = joinRefs(spec.Toolsets.Refs)
		}
		if spec.MCPConfigs != nil {
			cols["mcpConfigs"] = joinRefs(spec.MCPConfigs.Refs)
		}
	case kernel.KindCoordinators:
		spec := kernel.Decode[kernel.CoordinatorSpec](o.Spec)
		cols["sources"] = joinRefs(spec.SignalSourceRefs)
		cols["escalatesTo"] = joinRefs(spec.ChannelRefs)
		if spec.AgentRef != nil {
			cols["capability"] = spec.AgentRef.Name
		} else {
			cols["profile"] = spec.ProfileRef.Name
		}
		names := make([]string, 0, len(spec.Agents))
		for _, a := range spec.Agents {
			names = append(names, a.Name)
		}
		cols["agents"] = strings.Join(names, ", ")
	}
	for k, v := range cols {
		if v == "" {
			delete(cols, k)
		}
	}
	return cols
}

func joinRefs(refs []kernel.Ref) string {
	names := make([]string, 0, len(refs))
	for _, r := range refs {
		names = append(names, r.Name)
	}
	return strings.Join(names, ", ")
}

// ObjectYAML renders the object as YAML; the encoder is the kernel's, shared with
// the conversations module's detail view.
func ObjectYAML(o *kernel.Object) string { return kernel.ObjectYAML(o) }

// summaryLine is the one key fact per kind worth showing in a list.
func summaryLine(o *kernel.Object) string { //nolint:cyclop,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	switch o.Kind {
	case kernel.KindPipelines:
		return pipelineSummary(kernel.Decode[kernel.PipelineSpec](o.Spec))
	case kernel.KindChannels, kernel.KindSignalSources:
		if adapter := kernel.Decode[kernel.ServedSpec](o.Spec).Adapter; adapter != "" {
			return "adapter " + adapter
		}
	case kernel.KindSignals:
		status := kernel.Decode[kernel.SignalStatus](o.Status)
		if status.Reason != "" {
			return strings.ToLower(status.Phase) + " (" + status.Reason + ")"
		}
		if status.Phase != "" {
			return strings.ToLower(status.Phase)
		}
	case kernel.KindAgentProfiles:
		spec := kernel.Decode[kernel.ProfileSpec](o.Spec)
		if spec.RuntimeRef.Name != "" {
			return "runtime " + spec.RuntimeRef.Name
		}
	case kernel.KindConversations:
		v := kernel.ConversationView(o)
		if v.Spec.CausedBy != nil {
			return "member of " + v.Spec.CausedBy.Parent
		}
		if v.Status.Phase != "" {
			return strings.ToLower(v.Status.Phase)
		}
	case kernel.KindAgentCapabilities:
		spec := kernel.Decode[kernel.AgentCapabilitySpec](o.Spec)
		if spec.ProfileRef.Name != "" {
			return "profile " + spec.ProfileRef.Name
		}
	case kernel.KindCoordinators:
		spec := kernel.Decode[kernel.CoordinatorSpec](o.Spec)
		return kernel.Plural(len(spec.Agents), "agent")
	}
	return ""
}

func pipelineSummary(spec kernel.PipelineSpec) string {
	parts := []string{"profile " + spec.ProfileRef.Name}
	if spec.CapabilityRef != nil {
		parts = []string{"capability " + spec.CapabilityRef.Name}
	}
	if n := len(spec.SignalSourceRefs); n > 0 {
		parts = append(parts, kernel.Plural(n, "source"))
	}
	if n := len(spec.ChannelRefs); n > 0 {
		parts = append(parts, kernel.Plural(n, "channel"))
	}
	return strings.Join(parts, ", ")
}
