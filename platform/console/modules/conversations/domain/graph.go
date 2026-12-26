package domain

import (
	"sort"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// Objects is the read of the cache a conversation's graph is built from.
type Objects interface {
	Get(kind, name string) *kernel.Object
	List(kind string) []*kernel.Object
}

func nodeID(kind, name string) string { return kind + "/" + name }

// BuildGraph builds the per-conversation elements from the Conversation's OWN
// recorded bindings, never from the Pipeline's current spec.
//
// This is the load-bearing choice. A Conversation snapshots what it
// materialized, so after a re-wire this graph still shows the capabilities that
// run actually had, and reports that the current wiring differs. Reading the
// live Pipeline instead would silently rewrite history, and the forensic value
// of a per-conversation graph is precisely that it does not. Events are the
// caller's to attach.
func BuildGraph(objs Objects, conv *kernel.Object) contract.Graph {
	v := kernel.ConversationView(conv)
	b := &graphBuilder{objs: objs, convID: nodeID(kernel.KindConversations, conv.Metadata.Name)}
	b.g = contract.Graph{
		Nodes: []contract.GraphNode{{ID: b.convID, Kind: kernel.KindConversations, Name: conv.Metadata.Name, Health: kernel.HealthNone}},
		Edges: []contract.GraphEdge{},
	}
	b.addProfile(v.Spec.ProfileRef.Name)
	b.addChannels(v.Spec.ChannelRefs)
	// The capability layer the conversation MATERIALIZED, the whole reason this
	// graph is built from recorded bindings.
	for _, ref := range v.Spec.Toolsets.Names() {
		b.addRef(kernel.KindMCPToolsets, ref, "uses", b.convID)
	}
	for _, ref := range v.Spec.MCPConfigs.Names() {
		b.addRef(kernel.KindMCPConfigs, ref, "uses", b.convID)
	}
	b.addPod(v.Status.RuntimePod)
	b.addDrift(conv, v)
	sort.Slice(b.g.Nodes, func(i, j int) bool { return b.g.Nodes[i].ID < b.g.Nodes[j].ID })
	return b.g
}

type graphBuilder struct {
	objs   Objects
	convID string
	g      contract.Graph
}

// addRef draws one referenced object and the edge to it. An object that is GONE
// but that the conversation recorded is a fact worth drawing, not an omission:
// the run used it.
func (b *graphBuilder) addRef(kind, name, edgeKind, from string) {
	if name == "" {
		return
	}
	o := b.objs.Get(kind, name)
	if o != nil {
		b.g.Nodes = append(b.g.Nodes, graphNode(o))
	} else {
		b.g.Nodes = append(b.g.Nodes, missingGraphNode(kind, name))
	}
	b.g.Edges = append(b.g.Edges, contract.GraphEdge{From: from, To: nodeID(kind, name), Kind: edgeKind, Dangling: o == nil})
}

func (b *graphBuilder) addProfile(profile string) {
	b.addRef(kernel.KindAgentProfiles, profile, "answers", b.convID)
	prof := b.objs.Get(kernel.KindAgentProfiles, profile)
	if prof == nil {
		return
	}
	runtime := kernel.Decode[kernel.ProfileSpec](prof.Spec).RuntimeRef.Name
	if runtime == "" && b.objs.Get(kernel.KindAgentRuntimes, "default") != nil {
		runtime = "default"
	}
	b.addRef(kernel.KindAgentRuntimes, runtime, "uses", nodeID(kernel.KindAgentProfiles, profile))
}

func (b *graphBuilder) addChannels(refs []kernel.Ref) {
	for _, ref := range refs {
		b.addRef(kernel.KindChannels, ref.Name, "posts", b.convID)
		ch := b.objs.Get(kernel.KindChannels, ref.Name)
		if ch == nil {
			continue
		}
		if adapter := kernel.Decode[kernel.ServedSpec](ch.Spec).Adapter; adapter != "" {
			b.addRef(kernel.KindChannelAdapters, adapter, "served-by", nodeID(kernel.KindChannels, ref.Name))
		}
	}
}

func (b *graphBuilder) addPod(name string) {
	if pod := podNode(b.objs, name); pod != nil {
		b.g.Nodes = append(b.g.Nodes, *pod)
		b.g.Edges = append(b.g.Edges, contract.GraphEdge{From: b.convID, To: pod.ID, Kind: "uses"})
	}
}

func (b *graphBuilder) addDrift(conv *kernel.Object, v kernel.ConvView) {
	b.g.Pipeline = kernel.AttributePipeline(conv, b.objs.List(kernel.KindPipelines))
	if p := b.objs.Get(kernel.KindPipelines, b.g.Pipeline); p != nil {
		b.g.Drift = WiringDrift(kernel.Decode[kernel.PipelineSpec](p.Spec), v)
		b.g.Diverged = len(b.g.Drift) > 0
	}
}

func podNode(objs Objects, name string) *contract.GraphNode {
	if name == "" {
		return nil
	}
	pod := objs.Get(kernel.KindPods, name)
	if pod == nil {
		return nil
	}
	return &contract.GraphNode{ID: nodeID(kernel.KindPods, name), Kind: kernel.KindPods, Name: name, Health: kernel.PodHealth(pod)}
}

func graphNode(obj *kernel.Object) contract.GraphNode {
	h, reason, msg := kernel.HealthOf(obj)
	n := contract.GraphNode{
		ID: nodeID(obj.Kind, obj.Metadata.Name), Kind: obj.Kind, Name: obj.Metadata.Name,
		Health: h, Reason: reason, Message: msg, Icon: kernel.IconOf(obj),
	}
	switch obj.Kind {
	case kernel.KindChannelAdapters, kernel.KindSignalAdapters:
		spec := kernel.Decode[kernel.AdapterSpec](obj.Spec)
		n.Image = spec.Image
		if spec.ServedBy != nil && spec.ServedBy.Name != "" {
			n.ServedBy = nodeID(kernel.KindChannelAdapters, spec.ServedBy.Name)
		}
	case kernel.KindAgentRuntimes:
		n.Image = kernel.Decode[kernel.RuntimeSpec](obj.Spec).Image
	}
	return n
}

func missingGraphNode(kind, name string) contract.GraphNode {
	return contract.GraphNode{
		ID: nodeID(kind, name), Kind: kind, Name: name, Health: kernel.HealthBad,
		Reason: "NotFound", Message: "referenced " + kernel.Singular[kind] + " " + name + " does not exist",
	}
}

// WiringDrift lists the ways the pipeline's current spec differs from what the
// conversation recorded.
func WiringDrift(now kernel.PipelineSpec, conv kernel.ConvView) []string {
	var drift []string
	if now.ProfileRef.Name != conv.Spec.ProfileRef.Name {
		drift = append(drift, "profile: now "+now.ProfileRef.Name+", ran as "+conv.Spec.ProfileRef.Name)
	}
	if a, b := refNames(now.ChannelRefs), refNames(conv.Spec.ChannelRefs); !sameSet(a, b) {
		drift = append(drift, "channels: now ["+strings.Join(a, " ")+"], ran with ["+strings.Join(b, " ")+"]")
	}
	nowTools := []string{}
	if now.Toolsets != nil {
		nowTools = refNames(now.Toolsets.Refs)
	}
	if ran := conv.Spec.Toolsets.Names(); !sameOrder(nowTools, ran) {
		drift = append(drift, "toolsets: now ["+strings.Join(nowTools, " ")+"], ran with ["+strings.Join(ran, " ")+"]")
	}
	nowMCP := []string{}
	if now.MCPConfigs != nil {
		nowMCP = refNames(now.MCPConfigs.Refs)
	}
	if ran := conv.Spec.MCPConfigs.Names(); !sameOrder(nowMCP, ran) {
		drift = append(drift, "mcpConfigs: now ["+strings.Join(nowMCP, " ")+"], ran with ["+strings.Join(ran, " ")+"]")
	}
	return drift
}

func refNames(refs []kernel.Ref) []string {
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		out = append(out, r.Name)
	}
	return out
}

func sameOrder(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, v := range a {
		seen[v]++
	}
	for _, v := range b {
		seen[v]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}
