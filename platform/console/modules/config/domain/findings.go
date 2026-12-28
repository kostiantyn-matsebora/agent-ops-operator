// Package domain holds the config module's rules over plain data: the
// cross-object findings, who references whom, the row and detail each kind
// shows and the YAML of an object. It reads objects through the Objects port and
// touches no upstream.
package domain

import (
	"sort"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
)

// Objects is the cluster as the rules read it.
type Objects interface {
	List(kind string) []*kernel.Object
	Get(kind, name string) *kernel.Object
}

// Cross-object check names.
const (
	CheckDanglingRef     = "DanglingRef"
	CheckUnclaimedSource = "UnclaimedSource"
	CheckUnservedChannel = "UnservedChannel"
	CheckProfileRuntime  = "ProfileWithoutRuntime"
	CheckConfigSchema    = "ConfigSchemaViolation"
)

// Findings runs every cross-object check over the cache.
//
// These are ADVISORY. Where a reconciler already reports the same thing as a
// condition, the condition wins and appears as a `reported` problem; these exist
// for the relationships no single reconciler owns.
func Findings(o Objects) []contract.Finding { //nolint:cyclop,funlen,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	var out []contract.Finding
	exists := func(kind, name string) bool { return o.Get(kind, name) != nil }

	for _, p := range o.List(kernel.KindPipelines) {
		spec := kernel.Decode[kernel.PipelineSpec](p.Spec)
		check := func(kind, name string) {
			if name == "" || exists(kind, name) {
				return
			}
			out = append(out, contract.Finding{
				Kind: kernel.KindPipelines, Name: p.Metadata.Name, Check: CheckDanglingRef,
				Reason: "MissingReference", Ref: kernel.Singular[kind] + "/" + name,
				Message: "references " + kernel.Singular[kind] + " " + name + ", which does not exist",
			})
		}
		check(kernel.KindAgentProfiles, spec.ProfileRef.Name)
		for _, ref := range spec.SignalSourceRefs {
			check(kernel.KindSignalSources, ref.Name)
		}
		for _, ref := range spec.ChannelRefs {
			check(kernel.KindChannels, ref.Name)
		}
		if spec.Toolsets != nil {
			for _, ref := range spec.Toolsets.Refs {
				check(kernel.KindMCPToolsets, ref.Name)
			}
		}
		if spec.MCPConfigs != nil {
			for _, ref := range spec.MCPConfigs.Refs {
				check(kernel.KindMCPConfigs, ref.Name)
			}
		}
	}

	// An unclaimed source silently DROPS signals. The reconciler reports it on
	// the Wired condition, so this finding exists only when that condition has
	// not been written yet — otherwise the same problem would be listed twice.
	claimed := claimedSources(o)
	for _, s := range o.List(kernel.KindSignalSources) {
		if claimed[s.Metadata.Name] || s.Condition("Wired") != nil {
			continue
		}
		out = append(out, contract.Finding{
			Kind: kernel.KindSignalSources, Name: s.Metadata.Name, Check: CheckUnclaimedSource,
			Reason:  "NoPipelineClaim",
			Message: "no Pipeline references this source — its signals are dropped until one does",
		})
	}

	for _, ch := range o.List(kernel.KindChannels) {
		adapter := kernel.Decode[kernel.ServedSpec](ch.Spec).Adapter
		if adapter == "" || exists(kernel.KindChannelAdapters, adapter) {
			continue
		}
		out = append(out, contract.Finding{
			Kind: kernel.KindChannels, Name: ch.Metadata.Name, Check: CheckUnservedChannel,
			Reason: "NoServingAdapter", Ref: "ChannelAdapter/" + adapter,
			Message: "names adapter " + adapter + ", for which no ChannelAdapter exists",
		})
	}
	for _, src := range o.List(kernel.KindSignalSources) {
		adapter := kernel.Decode[kernel.ServedSpec](src.Spec).Adapter
		if adapter == "" || exists(kernel.KindSignalAdapters, adapter) {
			continue
		}
		out = append(out, contract.Finding{
			Kind: kernel.KindSignalSources, Name: src.Metadata.Name, Check: CheckUnservedChannel,
			Reason: "NoServingAdapter", Ref: "SignalAdapter/" + adapter,
			Message: "names adapter " + adapter + ", for which no SignalAdapter exists",
		})
	}

	// A profile whose runtimeRef resolves to nothing falls back to "default",
	// then to bootstrap config — so this is a warning, not a failure, and says so.
	for _, prof := range o.List(kernel.KindAgentProfiles) {
		ref := kernel.Decode[kernel.ProfileSpec](prof.Spec).RuntimeRef.Name
		if ref == "" {
			if !exists(kernel.KindAgentRuntimes, "default") {
				out = append(out, contract.Finding{
					Kind: kernel.KindAgentProfiles, Name: prof.Metadata.Name, Check: CheckProfileRuntime,
					Reason: "NoDefaultRuntime",
					Message: "declares no runtimeRef and no AgentRuntime named \"default\" exists — " +
						"runs fall back to the manager's bootstrap configuration",
				})
			}
			continue
		}
		if !exists(kernel.KindAgentRuntimes, ref) {
			out = append(out, contract.Finding{
				Kind: kernel.KindAgentProfiles, Name: prof.Metadata.Name, Check: CheckProfileRuntime,
				Reason: "MissingRuntime", Ref: "AgentRuntime/" + ref,
				Message: "runtimeRef names AgentRuntime " + ref + ", which does not exist",
			})
		}
	}

	// configSchema violations are reported by the manager on the served CR's
	// ConfigValid condition (advisory there too). Surfacing them here as a
	// derived finding would duplicate a reported one, so they are collected from
	// the condition instead — this is the one check the console does NOT redo.
	for _, kind := range []string{kernel.KindChannels, kernel.KindSignalSources} {
		for _, obj := range o.List(kind) {
			if c := obj.Condition("ConfigValid"); c != nil && c.Status == "False" {
				out = append(out, contract.Finding{
					Kind: kind, Name: obj.Metadata.Name, Check: CheckConfigSchema,
					Reason: c.Reason, Message: c.Message,
				})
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

// claimedSources names every source SOME Pipeline OR Coordinator claims —
// both kinds may (wiring.md: sources are shareable), so a source only a
// Coordinator claims must not read as unclaimed here.
func claimedSources(o Objects) map[string]bool {
	claimed := map[string]bool{}
	for _, p := range o.List(kernel.KindPipelines) {
		for _, ref := range kernel.Decode[kernel.PipelineSpec](p.Spec).SignalSourceRefs {
			claimed[ref.Name] = true
		}
	}
	for _, co := range o.List(kernel.KindCoordinators) {
		for _, ref := range kernel.Decode[kernel.CoordinatorSpec](co.Spec).SignalSourceRefs {
			claimed[ref.Name] = true
		}
	}
	return claimed
}
