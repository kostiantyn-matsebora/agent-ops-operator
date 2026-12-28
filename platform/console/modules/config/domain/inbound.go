package domain

import (
	"encoding/json"
	"sort"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
)

// InboundRefs finds everything pointing at (kind, name).
func InboundRefs(o Objects, kind, name string) []contract.InboundRef { //nolint:cyclop,funlen,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	var out []contract.InboundRef
	add := func(k, n, field, icon string) {
		out = append(out, contract.InboundRef{Kind: k, Name: n, Field: field, Icon: icon})
	}

	for _, p := range o.List(kernel.KindPipelines) {
		spec := kernel.Decode[kernel.PipelineSpec](p.Spec)
		icon := kernel.IconOf(p)
		switch kind {
		case kernel.KindAgentProfiles:
			if spec.ProfileRef.Name == name {
				add(kernel.KindPipelines, p.Metadata.Name, "profileRef", icon)
			}
		case kernel.KindSignalSources:
			for _, ref := range spec.SignalSourceRefs {
				if ref.Name == name {
					add(kernel.KindPipelines, p.Metadata.Name, "signalSourceRefs", icon)
				}
			}
		case kernel.KindChannels:
			for _, ref := range spec.ChannelRefs {
				if ref.Name == name {
					add(kernel.KindPipelines, p.Metadata.Name, "channelRefs", icon)
				}
			}
		case kernel.KindMCPToolsets:
			if spec.Toolsets != nil {
				for _, ref := range spec.Toolsets.Refs {
					if ref.Name == name {
						add(kernel.KindPipelines, p.Metadata.Name, "toolsets.refs", icon)
					}
				}
			}
		case kernel.KindMCPConfigs:
			if spec.MCPConfigs != nil {
				for _, ref := range spec.MCPConfigs.Refs {
					if ref.Name == name {
						add(kernel.KindPipelines, p.Metadata.Name, "mcpConfigs.refs", icon)
					}
				}
			}
		case kernel.KindAgentCapabilities:
			if spec.CapabilityRef != nil && spec.CapabilityRef.Name == name {
				add(kernel.KindPipelines, p.Metadata.Name, "capabilityRef", icon)
			}
		}
	}
	for _, co := range o.List(kernel.KindCoordinators) {
		spec := kernel.Decode[kernel.CoordinatorSpec](co.Spec)
		icon := kernel.IconOf(co)
		switch kind {
		case kernel.KindAgentProfiles:
			if spec.AgentRef == nil && spec.ProfileRef.Name == name {
				add(kernel.KindCoordinators, co.Metadata.Name, "profileRef", icon)
			}
		case kernel.KindSignalSources:
			for _, ref := range spec.SignalSourceRefs {
				if ref.Name == name {
					add(kernel.KindCoordinators, co.Metadata.Name, "signalSourceRefs", icon)
				}
			}
		case kernel.KindChannels:
			for _, ref := range spec.ChannelRefs {
				if ref.Name == name {
					add(kernel.KindCoordinators, co.Metadata.Name, "channelRefs", icon)
				}
			}
		case kernel.KindMCPToolsets:
			if spec.AgentRef == nil && spec.Toolsets != nil {
				for _, ref := range spec.Toolsets.Refs {
					if ref.Name == name {
						add(kernel.KindCoordinators, co.Metadata.Name, "toolsets.refs", icon)
					}
				}
			}
		case kernel.KindMCPConfigs:
			if spec.AgentRef == nil && spec.MCPConfigs != nil {
				for _, ref := range spec.MCPConfigs.Refs {
					if ref.Name == name {
						add(kernel.KindCoordinators, co.Metadata.Name, "mcpConfigs.refs", icon)
					}
				}
			}
		case kernel.KindAgentCapabilities:
			if spec.AgentRef != nil && spec.AgentRef.Name == name {
				add(kernel.KindCoordinators, co.Metadata.Name, "capabilityRef", icon)
			}
			for _, entry := range spec.Agents {
				if entry.CapabilityRef != nil && entry.CapabilityRef.Name == name {
					add(kernel.KindCoordinators, co.Metadata.Name, "agents["+entry.Name+"].capabilityRef", icon)
				}
			}
		case kernel.KindCoordinators:
			for _, entry := range spec.Agents {
				if entry.CoordinatorRef != nil && entry.CoordinatorRef.Name == name {
					add(kernel.KindCoordinators, co.Metadata.Name, "agents["+entry.Name+"].coordinatorRef", icon)
				}
			}
		}
	}
	switch kind {
	case kernel.KindChannelAdapters, kernel.KindSignalAdapters:
		served := kernel.KindChannels
		if kind == kernel.KindSignalAdapters {
			served = kernel.KindSignalSources
		}
		for _, obj := range o.List(served) {
			if kernel.Decode[kernel.ServedSpec](obj.Spec).Adapter == name {
				add(served, obj.Metadata.Name, "adapter", kernel.IconOf(obj))
			}
		}
		if kind == kernel.KindChannelAdapters {
			// an externally-served SignalAdapter points AT a ChannelAdapter
			for _, sa := range o.List(kernel.KindSignalAdapters) {
				var spec struct {
					ServedBy *struct{ Name string } `json:"servedBy,omitempty"`
				}
				_ = json.Unmarshal(sa.Spec, &spec)
				if spec.ServedBy != nil && spec.ServedBy.Name == name {
					add(kernel.KindSignalAdapters, sa.Metadata.Name, "servedBy", kernel.IconOf(sa))
				}
			}
		}
	case kernel.KindAgentRuntimes:
		for _, prof := range o.List(kernel.KindAgentProfiles) {
			if kernel.Decode[kernel.ProfileSpec](prof.Spec).RuntimeRef.Name == name {
				add(kernel.KindAgentProfiles, prof.Metadata.Name, "runtimeRef", kernel.IconOf(prof))
			}
		}
		for _, capObj := range o.List(kernel.KindAgentCapabilities) {
			if ref := kernel.Decode[kernel.AgentCapabilitySpec](capObj.Spec).RuntimeRef; ref != nil && ref.Name == name {
				add(kernel.KindAgentCapabilities, capObj.Metadata.Name, "runtimeRef", kernel.IconOf(capObj))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}
