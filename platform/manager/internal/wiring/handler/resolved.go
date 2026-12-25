package handler

import (
	"context"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/capspec"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/capability"
)

// Resolver serves what a Pipeline's wiring resolves to — the console's ONE
// way to see the composed allowlist without reimplementing composition
// itself.
type Resolver struct {
	Reader client.Reader
	// Control is the namespace the wiring is read from.
	Control string
}

// Resolve resolves a pipeline's capability, profile, runtime, toolsets and
// MCP servers into the console's resolved view. It is a pure query handler:
// its I/O uses context.Background() because a pure handler has no ctx to
// propagate.
func (r *Resolver) Resolve(q contract.PipelineResolvedQuery) (contract.PipelineResolved, error) {
	ctx := context.Background()
	var p agentopsv1alpha1.Pipeline
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Control, Name: q.Name}, &p); err != nil {
		return contract.PipelineResolved{}, kernel.Refuse(kernel.CodeNotFound, "unknown pipeline "+q.Name)
	}
	spec, err := capspec.ResolveCapability(ctx, r.Reader, &p)
	if err != nil {
		return contract.PipelineResolved{}, kernel.Refuse(kernel.CodeNotFound, "pipeline "+q.Name+": capability does not resolve")
	}
	out := contract.PipelineResolved{
		Pipeline:     p.Name,
		Profile:      spec.ProfileName(),
		ToolsMode:    capspec.ToolsModeOf(spec.Toolsets),
		AllowedTools: []string{},
		Toolsets:     []string{},
		MCPConfigs:   []string{},
		MCPServers:   []string{},
	}

	var profile agentopsv1alpha1.AgentProfile
	if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Control, Name: spec.ProfileName()}, &profile); err != nil {
		out.Unresolved = append(out.Unresolved, "AgentProfile/"+spec.ProfileName())
	} else {
		out.Runtime = capability.RuntimeName(runtimeRefName(spec.RuntimeRef), runtimeRefName(profile.Spec.RuntimeRef)) //nolint:staticcheck // the profile's deprecated runtimeRef is read for one release, below the capability's own
	}
	r.addToolsets(ctx, &spec, &out)
	r.addMCPServers(ctx, &spec, &out)
	return out, nil
}

func runtimeRefName(ref *agentopsv1alpha1.ObjectRef) string {
	if ref == nil {
		return ""
	}
	return ref.Name
}

// addToolsets fills out's toolsets and allowed tools, reporting refs that
// resolve to nothing.
//
// Composed through the SAME function dispatch uses, over the same inputs.
// Reimplementing composition here is the one thing this endpoint exists to
// prevent — the console asks precisely so a second implementation cannot
// drift from the one that runs.
func (r *Resolver) addToolsets(ctx context.Context, spec *agentopsv1alpha1.AgentCapabilitySpec, out *contract.PipelineResolved) {
	var byRef [][]string
	if spec.Toolsets != nil {
		for _, ref := range spec.Toolsets.Refs {
			out.Toolsets = append(out.Toolsets, ref.Name)
			var ts agentopsv1alpha1.MCPToolset
			if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Control, Name: ref.Name}, &ts); err != nil {
				out.Unresolved = append(out.Unresolved, "MCPToolset/"+ref.Name)
				continue
			}
			byRef = append(byRef, ts.Spec.Tools)
		}
	}
	// dispatch composes it; this endpoint only splits the wire form back into a
	// list for the console. An empty binding stays an EMPTY list — a pipeline
	// granting no tools is a configuration, not a defect to paper over.
	if tools := capspec.EffectiveAllowedTools(byRef); tools != "" {
		out.AllowedTools = strings.Split(tools, ",")
	}
}

// addMCPServers fills out's MCP configs and the server keys after the
// later-wins overlay, reporting refs that resolve to nothing.
func (r *Resolver) addMCPServers(ctx context.Context, spec *agentopsv1alpha1.AgentCapabilitySpec, out *contract.PipelineResolved) {
	if spec.MCPConfigs == nil {
		return
	}
	seen := map[string]bool{}
	for _, ref := range spec.MCPConfigs.Refs {
		out.MCPConfigs = append(out.MCPConfigs, ref.Name)
		var cfg agentopsv1alpha1.MCPConfig
		if err := r.Reader.Get(ctx, types.NamespacedName{Namespace: r.Control, Name: ref.Name}, &cfg); err != nil {
			out.Unresolved = append(out.Unresolved, "MCPConfig/"+ref.Name)
			continue
		}
		for key := range cfg.Spec.Servers {
			if !seen[key] {
				seen[key] = true
				out.MCPServers = append(out.MCPServers, key)
			}
		}
	}
	sort.Strings(out.MCPServers)
}
