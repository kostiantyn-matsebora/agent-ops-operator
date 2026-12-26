// Package domain holds the topology module's rules over plain data: the wiring
// graph derived from specs and reported conditions, the components the
// repository builds and the pods that run them, and how windowed traffic is
// credited to drawn edges.
//
// The console asserts NOTHING the cluster does not already say. Every node's
// health is a condition some reconciler wrote (Ready / Served / Wired), and every
// edge is a reference some spec contains: the graph can disagree with `kubectl`
// only by way of a stale cache, never by way of an opinion.
package domain

import (
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/contract"
)

// Objects is the cluster as the rules read it.
type Objects interface {
	List(kind string) []*kernel.Object
	Get(kind, name string) *kernel.Object
}

// eventNodeKinds translates an activity event's node kind to a resource plural.
// The manager names nodes in singular-ish kebab ("signal-source"); the graph
// keys on resource plurals. Anything unmapped (manager, conversation) is not a
// wiring node and animates nothing.
var eventNodeKinds = map[string]string{ //nolint:gochecknoglobals // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	"signal-adapter":  kernel.KindSignalAdapters,
	"signal-source":   kernel.KindSignalSources,
	"pipeline":        kernel.KindPipelines,
	"profile":         kernel.KindAgentProfiles,
	"runtime":         kernel.KindAgentRuntimes,
	"channel":         kernel.KindChannels,
	"channel-adapter": kernel.KindChannelAdapters,
	"toolset":         kernel.KindMCPToolsets,
	"mcp-config":      kernel.KindMCPConfigs,
	"conversation":    kernel.KindConversations,
	"coordinator":     kernel.KindCoordinators,
	"capability":      kernel.KindAgentCapabilities,
}

// applyTraffic attaches windowed edge stats to the graph, serves them raw for
// the views drawn in the browser, and adds the components only a hop names.
//
// A hop is not always the drawn edge it names, and this is where that is
// reconciled. Two mismatches would otherwise leave most of the flow invisible —
// which is exactly what a first look at the live graph showed, with only
// source -> pipeline animating while everything else moved in silence:
//
//  1. DIRECTION. A signal travels adapter -> source; the graph draws that
//     relationship as source -> adapter (`served-by`). Traffic on an edge means
//     "these two exchanged something", so matching is UNDIRECTED.
//  2. CONVERSATION ENDPOINTS. Ops and inbound messages name a CONVERSATION,
//     which has no edge to a channel or an adapter. The conversation is
//     attributed to its pipeline and the hop is credited to that pipeline's
//     edge — the movement is real and it did cross that edge.
//
// A run needs no reconciling any more: the runtime edge is drawn from the
// Pipeline, which is where the run hop starts.
//
// What is still credited to nothing: hops whose endpoints resolve to no wiring
// pair at all. Those belong to the per-conversation view, and inventing an edge
// for them would draw wiring that does not exist.
func ApplyTraffic(objs Objects, t *contract.Topology, stats []kernel.EdgeStat, window time.Duration) { //nolint:cyclop,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	merged := map[string]*contract.EdgeTraffic{}
	credit := func(id string, s *kernel.EdgeStat) {
		cur := merged[id]
		if cur == nil {
			cur = &contract.EdgeTraffic{}
			merged[id] = cur
		}
		cur.Events += s.Events
		cur.Errors += s.Errors
		cur.RatePerMin += s.RatePerMin
		if s.P50LatencyMs > cur.P50LatencyMs {
			cur.P50LatencyMs = s.P50LatencyMs
		}
		if s.MaxLatencyMs > cur.MaxLatencyMs {
			cur.MaxLatencyMs = s.MaxLatencyMs
		}
		if s.LastTS > cur.LastTS {
			cur.LastTS = s.LastTS
		}
		cur.Unconfirmed = cur.Unconfirmed || s.Unconfirmed
	}

	// Index the drawn edges so a resolved pair can be found in either direction.
	drawn := map[string]string{}
	for _, e := range t.Edges {
		drawn[e.From+"|"+e.To] = e.From + "->" + e.To
		drawn[e.To+"|"+e.From] = e.From + "->" + e.To
	}
	link := func(a, b string, s *kernel.EdgeStat) bool {
		if id, ok := drawn[a+"|"+b]; ok {
			credit(id, s)
			return true
		}
		return false
	}

	for i := range stats {
		s := &stats[i]
		for _, pair := range wiringPairs(objs, s.From, s.To) {
			if link(pair[0], pair[1], s) {
				break
			}
		}
	}

	for i := range t.Edges {
		if tr := merged[t.Edges[i].From+"->"+t.Edges[i].To]; tr != nil {
			t.Edges[i].Traffic = tr
		}
	}
	t.WindowSeconds = window.Seconds()
	t.EventNodeKinds = eventNodeKinds
	t.Hops = stats
	if t.Hops == nil {
		t.Hops = []kernel.EdgeStat{}
	}
	addObservedComponents(t, stats)
}

// wiringPairs resolves one hop's endpoints into the wiring node pairs it may
// have crossed, most direct first. The caller credits the first one drawn.
func wiringPairs(objs Objects, from, to kernel.NodeRef) [][2]string {
	fromID, fromOK := wiringNode(objs, from)
	toID, toOK := wiringNode(objs, to)

	var out [][2]string
	if fromOK && toOK {
		out = append(out, [2]string{fromID, toID})
	}
	// One endpoint is a conversation (ops, inbound) with no edge of its own to
	// the other. Credit its pipeline: that is the wiring the movement
	// travelled, and the conversation view shows the per-conversation detail.
	if fromOK && to.Kind == "conversation" {
		if route := routeNodeOfConversation(objs, to.Name); route != "" {
			out = append(out, [2]string{fromID, route})
		}
	}
	if toOK && from.Kind == "conversation" {
		if route := routeNodeOfConversation(objs, from.Name); route != "" {
			out = append(out, [2]string{route, toID})
		}
	}
	return out
}

// wiringNode maps an activity node reference to a graph node id.
func wiringNode(objs Objects, n kernel.NodeRef) (string, bool) {
	kind, ok := eventNodeKinds[n.Kind]
	if !ok || n.Name == "" {
		return "", false
	}
	return nodeID(kind, n.Name), true
}

// routeNodeOfConversation names the drawn node a conversation's traffic is
// credited to: its Pipeline, else the Coordinator that opened it, else — for
// a member a Coordinator invoked — the capability (or nested Coordinator) the
// invocation named. "" when it can be attributed to none, never a guess.
func routeNodeOfConversation(objs Objects, name string) string {
	conv := objs.Get(kernel.KindConversations, name)
	if conv == nil {
		return ""
	}
	return routeNode(conv, objs.List(kernel.KindPipelines), objs.List(kernel.KindCoordinators), objs.List(kernel.KindConversations))
}

func routeNode(conv *kernel.Object, pipelines, coordinators, conversations []*kernel.Object) string {
	if p := kernel.AttributePipeline(conv, pipelines); p != "" {
		return nodeID(kernel.KindPipelines, p)
	}
	if co := kernel.AttributeCoordinator(conv, coordinators); co != "" {
		return nodeID(kernel.KindCoordinators, co)
	}
	return memberTargetNode(conv, coordinators, conversations)
}

// memberTargetNode resolves a member conversation to the agents[] entry that
// invoked it: the parent's Coordinator names the entry, and the entry names
// the AgentCapability (or nested Coordinator) it runs. A member invoked by a
// member reads the nearer parent's own coordinatorRef, which createMember sets
// only when the entry nested a Coordinator — exactly the one that holds the
// next entries.
func memberTargetNode(conv *kernel.Object, coordinators, conversations []*kernel.Object) string {
	causedBy := kernel.ConversationView(conv).Spec.CausedBy
	if causedBy == nil || causedBy.Parent == "" || causedBy.Entry == "" {
		return ""
	}
	parent := conversationByUID(conversations, causedBy.Parent)
	if parent == nil {
		return ""
	}
	coName := kernel.AttributeCoordinator(parent, coordinators)
	if coName == "" {
		return ""
	}
	co := coordinatorByName(coordinators, coName)
	if co == nil {
		return ""
	}
	for _, entry := range kernel.Decode[kernel.CoordinatorSpec](co.Spec).Agents {
		if entry.Name == causedBy.Entry {
			return agentEntryTargetNode(entry)
		}
	}
	return ""
}

func conversationByUID(conversations []*kernel.Object, uid string) *kernel.Object {
	for _, o := range conversations {
		if o.Metadata.UID == uid {
			return o
		}
	}
	return nil
}

func coordinatorByName(coordinators []*kernel.Object, name string) *kernel.Object {
	for _, co := range coordinators {
		if co.Metadata.Name == name {
			return co
		}
	}
	return nil
}

// agentEntryTargetNode resolves one Coordinator agents[] entry to the node it
// targets on the graph — a capability or a nested coordinator.
func agentEntryTargetNode(entry kernel.CoordinatorAgentEntry) string {
	switch {
	case entry.CapabilityRef != nil && entry.CapabilityRef.Name != "":
		return nodeID(kernel.KindAgentCapabilities, entry.CapabilityRef.Name)
	case entry.CoordinatorRef != nil && entry.CoordinatorRef.Name != "":
		return nodeID(kernel.KindCoordinators, entry.CoordinatorRef.Name)
	}
	return ""
}

func nodeID(kind, name string) string { return kind + "/" + name }

func newNode(obj *kernel.Object) contract.Node {
	h, reason, msg := kernel.HealthOf(obj)
	n := contract.Node{
		ID: nodeID(obj.Kind, obj.Metadata.Name), Kind: obj.Kind, Name: obj.Metadata.Name,
		Health: h, Reason: reason, Message: msg, Bundle: bundleOf(obj), Icon: kernel.IconOf(obj),
	}
	switch obj.Kind {
	case kernel.KindChannelAdapters, kernel.KindSignalAdapters:
		spec := kernel.Decode[kernel.AdapterSpec](obj.Spec)
		n.Image, n.Externals = spec.Image, spec.Externals
		if spec.ServedBy != nil && spec.ServedBy.Name != "" {
			n.ServedBy = nodeID(kernel.KindChannelAdapters, spec.ServedBy.Name)
		}
	case kernel.KindAgentRuntimes:
		n.Image = kernel.Decode[kernel.RuntimeSpec](obj.Spec).Image
		n.Harness, n.Vendor = runtimeFacts(n.Image)
	case kernel.KindConversations:
		v := kernel.ConversationView(obj)
		n.Phase = v.Status.Phase
		if v.Status.RuntimePod != "" {
			n.RuntimePod = nodeID(kernel.KindPods, v.Status.RuntimePod)
		}
	}
	return n
}

// chartLabel is Helm's own label naming the chart, and version, that rendered
// an object. The chart stamps it on every CR a bundle renders.
const chartLabel = "helm.sh/chart"

var chartVersion = regexp.MustCompile(`-v?[0-9]+\.[0-9]+\.[0-9]+.*$`) //nolint:gocritic // moved from the root package by console-modular-architecture, which the ratchet reads as new lines

// bundleOf reads the bundle that installed an object from its Helm label.
func bundleOf(obj *kernel.Object) string {
	return chartVersion.ReplaceAllString(obj.Metadata.Labels[chartLabel], "")
}

// knownRuntimes are the runtime images this repository builds, keyed by the
// image's last path segment. A derived image matches nothing and is shown
// with no harness and no vendor rather than a guessed one.
var knownRuntimes = map[string][2]string{ //nolint:gochecknoglobals // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	"agentops-runtime-claude":  {"Claude Code", "Anthropic"},
	"agentops-runtime-ollama":  {"agent-ops", "Ollama"},
	"agentops-runtime-copilot": {"Copilot SDK", "GitHub"},
}

// runtimeFacts names the harness and vendor of a runtime image.
func runtimeFacts(image string) (harness, vendor string) {
	repo := image
	if at := strings.IndexByte(repo, '@'); at >= 0 {
		repo = repo[:at]
	}
	if slash := strings.LastIndexByte(repo, '/'); slash >= 0 {
		repo = repo[slash+1:]
	}
	if colon := strings.IndexByte(repo, ':'); colon >= 0 {
		repo = repo[:colon]
	}
	f := knownRuntimes[repo]
	return f[0], f[1]
}

// missingNode stands in for a reference that resolves to nothing, so a typo in
// `spec.adapter` or a deleted channel shows up as a broken edge instead of
// disappearing from the picture.
func missingNode(kind, name string) contract.Node {
	return contract.Node{
		ID: nodeID(kind, name), Kind: kind, Name: name, Health: kernel.HealthBad,
		Reason: "NotFound", Message: "referenced " + kernel.Singular[kind] + " " + name + " does not exist",
	}
}

// BuildTopology derives the graph from the cache.
func BuildTopology(c Objects, badges map[string]contract.Badge) contract.Topology { //nolint:cyclop,funlen,gocognit // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	nodes := map[string]contract.Node{}
	var edges []contract.Edge
	referenced := map[string]bool{}

	add := func(obj *kernel.Object) {
		id := nodeID(obj.Kind, obj.Metadata.Name)
		if _, ok := nodes[id]; !ok {
			nodes[id] = newNode(obj)
		}
	}
	// reference resolves a ref to a node, materializing a placeholder when the
	// target is missing, and reports whether it existed.
	reference := func(kind, name string) bool {
		id := nodeID(kind, name)
		referenced[id] = true
		if obj := c.Get(kind, name); obj != nil {
			if _, ok := nodes[id]; !ok {
				nodes[id] = newNode(obj)
			}
			return true
		}
		if _, ok := nodes[id]; !ok {
			nodes[id] = missingNode(kind, name)
		}
		return false
	}

	// ALL TWELVE KINDS, not just the wiring spine. "What can this agent actually
	// reach" is a question about MCPToolsets, MCPConfigs and AgentRuntimes, so
	// they are on the graph and the Display panel folds them away — rather than
	// being absent and unfoldable. AgentCapability and Coordinator join them for
	// the same reason: a capability nothing yet references is still on the
	// graph, distinct from being absent.
	for _, kind := range []string{
		kernel.KindSignalSources, kernel.KindChannels, kernel.KindAgentProfiles, kernel.KindAgentRuntimes,
		kernel.KindPipelines, kernel.KindChannelAdapters, kernel.KindSignalAdapters, kernel.KindMCPToolsets, kernel.KindMCPConfigs,
		kernel.KindConversations, kernel.KindAgentCapabilities, kernel.KindCoordinators,
	} {
		for _, obj := range c.List(kind) {
			add(obj)
		}
	}

	// adapter edges: a Channel/SignalSource names its serving implementation
	for _, kind := range []string{kernel.KindChannels, kernel.KindSignalSources} {
		adapterKind := kernel.KindChannelAdapters
		if kind == kernel.KindSignalSources {
			adapterKind = kernel.KindSignalAdapters
		}
		for _, obj := range c.List(kind) {
			spec := kernel.Decode[kernel.ServedSpec](obj.Spec)
			if spec.Adapter == "" {
				continue
			}
			// An adapter that does not exist is the diagnosable case: the
			// channel already reports Served=False, and the broken edge says
			// which name failed to resolve.
			exists := reference(adapterKind, spec.Adapter)
			edges = append(edges, contract.Edge{
				From: nodeID(kind, obj.Metadata.Name), To: nodeID(adapterKind, spec.Adapter),
				Kind: "served-by", Dangling: !exists,
			})
		}
	}

	// wiring edges: sources → pipeline → profile, pipeline → channels
	for _, obj := range c.List(kernel.KindPipelines) {
		spec := kernel.Decode[kernel.PipelineSpec](obj.Spec)
		pid := nodeID(kernel.KindPipelines, obj.Metadata.Name)
		for _, ref := range spec.SignalSourceRefs {
			exists := reference(kernel.KindSignalSources, ref.Name)
			edges = append(edges, contract.Edge{From: nodeID(kernel.KindSignalSources, ref.Name), To: pid, Kind: "feeds", Dangling: !exists})
		}
		for _, ref := range spec.ChannelRefs {
			exists := reference(kernel.KindChannels, ref.Name)
			edges = append(edges, contract.Edge{From: pid, To: nodeID(kernel.KindChannels, ref.Name), Kind: "posts", Dangling: !exists})
		}
		// capability edges: either ONE edge to the AgentCapability this route
		// references, or — inlined — the same edges drawn directly from the
		// Pipeline, exactly as before capabilityRef existed. The two are
		// mutually exclusive on the CRD, so never both.
		if spec.CapabilityRef != nil && spec.CapabilityRef.Name != "" {
			exists := reference(kernel.KindAgentCapabilities, spec.CapabilityRef.Name)
			edges = append(edges, contract.Edge{From: pid, To: nodeID(kernel.KindAgentCapabilities, spec.CapabilityRef.Name), Kind: "capability", Dangling: !exists})
		} else {
			edges = append(edges, capabilityEdges(reference, c, pid, kernel.AgentCapabilitySpec{
				ProfileRef: spec.ProfileRef, RuntimeRef: spec.RuntimeRef,
				Toolsets: spec.Toolsets, MCPConfigs: spec.MCPConfigs,
			})...)
		}
	}

	// an AgentCapability draws its OWN declared edges regardless of whether
	// anything references it — an unwired one is still fully described, and
	// the reference() calls above mark it referenced when something is.
	for _, obj := range c.List(kernel.KindAgentCapabilities) {
		spec := kernel.Decode[kernel.AgentCapabilitySpec](obj.Spec)
		edges = append(edges, capabilityEdges(reference, c, nodeID(kernel.KindAgentCapabilities, obj.Metadata.Name), spec)...)
	}

	// Coordinator: claims sources like a Pipeline, its OWN capability is
	// either inlined or referenced exactly like a Pipeline's, its channels are
	// escalation-only (never an ordinary post), and its agents[] are what it
	// may INVOKE — an ordinary AgentCapability member or a nested Coordinator.
	for _, obj := range c.List(kernel.KindCoordinators) {
		spec := kernel.Decode[kernel.CoordinatorSpec](obj.Spec)
		cid := nodeID(kernel.KindCoordinators, obj.Metadata.Name)
		for _, ref := range spec.SignalSourceRefs {
			exists := reference(kernel.KindSignalSources, ref.Name)
			edges = append(edges, contract.Edge{From: nodeID(kernel.KindSignalSources, ref.Name), To: cid, Kind: "feeds", Dangling: !exists})
		}
		for _, ref := range spec.ChannelRefs {
			exists := reference(kernel.KindChannels, ref.Name)
			edges = append(edges, contract.Edge{From: cid, To: nodeID(kernel.KindChannels, ref.Name), Kind: "escalates-to", Dangling: !exists})
		}
		if spec.AgentRef != nil && spec.AgentRef.Name != "" {
			exists := reference(kernel.KindAgentCapabilities, spec.AgentRef.Name)
			edges = append(edges, contract.Edge{From: cid, To: nodeID(kernel.KindAgentCapabilities, spec.AgentRef.Name), Kind: "capability", Dangling: !exists})
		} else {
			edges = append(edges, capabilityEdges(reference, c, cid, spec.AgentCapabilitySpec)...)
		}
		for _, entry := range spec.Agents {
			switch {
			case entry.CapabilityRef != nil && entry.CapabilityRef.Name != "":
				exists := reference(kernel.KindAgentCapabilities, entry.CapabilityRef.Name)
				edges = append(edges, contract.Edge{From: cid, To: nodeID(kernel.KindAgentCapabilities, entry.CapabilityRef.Name), Kind: "invokes", Dangling: !exists})
			case entry.CoordinatorRef != nil && entry.CoordinatorRef.Name != "":
				exists := reference(kernel.KindCoordinators, entry.CoordinatorRef.Name)
				edges = append(edges, contract.Edge{From: cid, To: nodeID(kernel.KindCoordinators, entry.CoordinatorRef.Name), Kind: "invokes", Dangling: !exists})
			}
		}
	}

	// pipeline/coordinator → conversation: what each route opened. A
	// conversation neither can be attributed to stands alone rather than on a
	// guess.
	pipelines := c.List(kernel.KindPipelines)
	coordinators := c.List(kernel.KindCoordinators)
	convs := c.List(kernel.KindConversations)
	for _, conv := range convs {
		if p := kernel.AttributePipeline(conv, pipelines); p != "" {
			edges = append(edges, contract.Edge{From: nodeID(kernel.KindPipelines, p), To: nodeID(kernel.KindConversations, conv.Metadata.Name), Kind: "opened"})
		}
		if co := kernel.AttributeCoordinator(conv, coordinators); co != "" {
			edges = append(edges, contract.Edge{From: nodeID(kernel.KindCoordinators, co), To: nodeID(kernel.KindConversations, conv.Metadata.Name), Kind: "opened"})
		}
		// A member the Coordinator invoked was opened by the capability its
		// entry names, which is what carries the member's run, model and tool
		// activity onto that capability's own edges.
		if node := memberTargetNode(conv, coordinators, convs); node != "" {
			edges = append(edges, contract.Edge{From: node, To: nodeID(kernel.KindConversations, conv.Metadata.Name), Kind: "opened"})
		}
	}

	// live activity per pipeline
	for pid, counts := range badges {
		if n, ok := nodes[pid]; ok {
			n.Active, n.Recent = counts.Active, counts.Recent
			nodes[pid] = n
		}
	}

	// Detached = nothing wires it. For a SignalSource that is the
	// signal-dropping state the Wired condition already reports; drawing it
	// off to the side is what makes it findable without kubectl. For an
	// AgentCapability it is the ORDINARY state of one that exists only to be
	// referenced — distinct from kernel.Health, which comes solely from its own
	// Ready condition (a capability with a dangling profileRef is unwired
	// AND misconfigured; one nobody has wired yet is unwired and fine).
	// Pipelines and Coordinators are never candidates: they are routes,
	// addressed directly, never themselves the referenced end.
	out := make([]contract.Node, 0, len(nodes))
	for id, n := range nodes { //nolint:gocritic // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		if n.Kind == kernel.KindSignalSources || n.Kind == kernel.KindChannels || n.Kind == kernel.KindAgentCapabilities {
			n.Detached = !referenced[id]
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	sortEdges(edges)
	t := contract.Topology{Nodes: out, Edges: edges, Hops: []kernel.EdgeStat{}}
	buildComponents(c, &t)
	return t
}

func sortEdges(edges []contract.Edge) {
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
}

// pipelineRuntime names the runtime a Pipeline runs on, by the manager's own
// chain: the Pipeline's ref, then the profile's deprecated one, then
// `default` when it exists. Empty means the bootstrap fallback, which has no
// node to point at.
// resolvedRuntime names the runtime a capability's conversations run on, by
// the manager's own precedence — shared by a Pipeline's inline fields, a
// Coordinator's, and an AgentCapability's own.
func resolvedRuntime(c Objects, runtimeRef *kernel.Ref, profileName string) string {
	if runtimeRef != nil && runtimeRef.Name != "" {
		return runtimeRef.Name
	}
	if p := c.Get(kernel.KindAgentProfiles, profileName); p != nil {
		if name := kernel.Decode[kernel.ProfileSpec](p.Spec).RuntimeRef.Name; name != "" {
			return name
		}
	}
	if c.Get(kernel.KindAgentRuntimes, "default") != nil {
		return "default"
	}
	return ""
}

// capabilityEdges draws the edges an AgentCapabilitySpec's own fields
// declare, from ownerID — used for a Pipeline's or Coordinator's INLINE
// capability, and for an AgentCapability's own spec (always, whether or not
// anything references it).
func capabilityEdges(reference func(kind, name string) bool, c Objects, ownerID string, spec kernel.AgentCapabilitySpec) []contract.Edge {
	var edges []contract.Edge
	if spec.ProfileRef.Name != "" {
		exists := reference(kernel.KindAgentProfiles, spec.ProfileRef.Name)
		edges = append(edges, contract.Edge{From: ownerID, To: nodeID(kernel.KindAgentProfiles, spec.ProfileRef.Name), Kind: "answers", Dangling: !exists})
	}
	if spec.Toolsets != nil {
		for _, ref := range spec.Toolsets.Refs {
			exists := reference(kernel.KindMCPToolsets, ref.Name)
			edges = append(edges, contract.Edge{From: ownerID, To: nodeID(kernel.KindMCPToolsets, ref.Name), Kind: "uses", Dangling: !exists})
		}
	}
	if spec.MCPConfigs != nil {
		for _, ref := range spec.MCPConfigs.Refs {
			exists := reference(kernel.KindMCPConfigs, ref.Name)
			edges = append(edges, contract.Edge{From: ownerID, To: nodeID(kernel.KindMCPConfigs, ref.Name), Kind: "uses", Dangling: !exists})
		}
	}
	// runs-on: what EXECUTES the capability. Execution is wiring, so the edge
	// starts at the owner and never at the profile.
	if name := resolvedRuntime(c, spec.RuntimeRef, spec.ProfileRef.Name); name != "" {
		exists := reference(kernel.KindAgentRuntimes, name)
		edges = append(edges, contract.Edge{From: ownerID, To: nodeID(kernel.KindAgentRuntimes, name), Kind: "runs-on", Dangling: !exists})
	}
	return edges
}
