package main

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The wiring graph, derived from CR spec and reported conditions only.
//
// The console asserts NOTHING the cluster does not already say. Every node's
// health is a condition some reconciler wrote (Ready / Served / Wired), and
// every edge is a reference some spec contains. That is the property worth
// protecting: the graph can disagree with `kubectl` only by way of a stale
// cache, never by way of an opinion.

// Ref is an ObjectRef as it appears in specs.
type Ref struct {
	Name string `json:"name"`
}

// pipelineSpec is the console's read of Pipeline.spec.
//
// ProfileRef/RuntimeRef/Toolsets/MCPConfigs are the INLINE capability fields —
// populated only when CapabilityRef is absent, mutually exclusive per the CRD's
// own CEL rule (design D-A). A Pipeline naming CapabilityRef carries none of
// them, and the graph draws one "capability" edge to the AgentCapability
// instead of drawing these directly — see capabilityFrom.
type pipelineSpec struct {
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

// agentCapabilitySpec is the console's read of AgentCapability.spec — the same
// four capability fields a Pipeline or Coordinator may inline instead,
// decoded standalone here and via the two owners' own inline fields.
type agentCapabilitySpec struct {
	ProfileRef Ref  `json:"profileRef,omitempty"`
	RuntimeRef *Ref `json:"runtimeRef,omitempty"`
	// Toolsets carries the same shape as pipelineSpec.Toolsets (Mode included,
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

// coordinatorAgentEntry is the console's read of one Coordinator.spec.agents[]
// entry — exactly one of the two refs, per the CRD's own CEL rule.
type coordinatorAgentEntry struct {
	Name           string `json:"name"`
	CapabilityRef  *Ref   `json:"capabilityRef,omitempty"`
	CoordinatorRef *Ref   `json:"coordinatorRef,omitempty"`
}

// coordinatorSpec is the console's read of Coordinator.spec. The embedded
// agentCapabilitySpec is the coordinating agent's OWN capability, inline —
// mutually exclusive with AgentRef, exactly as on a Pipeline.
type coordinatorSpec struct {
	agentCapabilitySpec
	AgentRef         *Ref                    `json:"capabilityRef,omitempty"`
	SignalSourceRefs []Ref                   `json:"signalSourceRefs,omitempty"`
	ChannelRefs      []Ref                   `json:"channelRefs,omitempty"`
	Agents           []coordinatorAgentEntry `json:"agents,omitempty"`
}

// servedSpec is the shared shape of Channel.spec and SignalSource.spec as far
// as the graph cares: which adapter implementation serves it.
type servedSpec struct {
	Adapter string `json:"adapter,omitempty"`
}

// adapterSpec is the console's read of ChannelAdapter.spec and
// SignalAdapter.spec: the implementation's image, whose process serves it,
// and the systems outside the install it declares it faces.
type adapterSpec struct {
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

// runtimeSpec is the console's read of AgentRuntime.spec.
type runtimeSpec struct {
	Image string `json:"image,omitempty"`
}

// signalSpec is the console's read of Signal.spec — the listing columns only.
// The per-claimant detail is rendered client-side from the full object the
// detail view already carries (`Detail.Object.Status`, passed through
// verbatim), never recomputed here.
type signalSpec struct {
	SourceRef    Ref    `json:"sourceRef"`
	InitiationID string `json:"initiationId"`
}

// signalStatus is the console's read of Signal.status — the roll-up phase and
// its drop reason, for the listing column and the summary line.
type signalStatus struct {
	Phase  string `json:"phase,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// profileSpec is the console's read of AgentProfile.spec (identity only —
// profiles carry no capabilities, so there is nothing else here to draw).
type profileSpec struct {
	RuntimeRef Ref `json:"runtimeRef,omitempty"`
	Repository *struct {
		URL string `json:"url,omitempty"`
		Ref string `json:"ref,omitempty"`
	} `json:"repository,omitempty"`
}

func decodeSpec[T any](raw json.RawMessage) T {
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
var healthConditions = map[string][]string{
	kindPipelines:         {"Ready"},
	kindChannels:          {"Served"},
	kindSignalSources:     {"Served", "Wired"},
	kindChannelAdapters:   {"Ready"},
	kindSignalAdapters:    {"Ready"},
	kindAgentCapabilities: {"Ready"},
	kindCoordinators:      {"Ready"},
}

// Node is one vertex of the topology graph.
type Node struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // resource plural
	Name   string `json:"name"`
	Health Health `json:"health"`
	// Reason/Message carry the FAILING condition verbatim — the whole point of
	// showing an unclaimed source is showing why it drops signals.
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// Detached marks a node no pipeline references (an unclaimed source, an
	// unwired channel): rendered off the wiring, since that IS its state.
	Detached bool `json:"detached,omitempty"`
	// Active/Recent are live conversation counts, set for pipeline nodes.
	Active int `json:"active"`
	Recent int `json:"recent"`

	// Icon is the object's declared icon reference, verbatim, for every
	// CRD-kind node: the graph draws it in the node's mark, as the list draws
	// it beside the name. Empty for a kind whose spec carries no icon, or an
	// object that declares none — the kind default is the DRAWING SURFACE's
	// job (entity-icons, design D-4), never substituted here.
	Icon string `json:"icon,omitempty"`
	// Bundle is the chart bundle that installs the object, read from its
	// `helm.sh/chart` label with the version dropped. Empty for the parent
	// chart's shared substrate and for anything applied by hand.
	Bundle string `json:"bundle,omitempty"`
	// Image is the implementation's image: an adapter's or a runtime's spec.
	Image string `json:"image,omitempty"`
	// Harness and Vendor are set on runtimes whose image is one this
	// repository builds. A derived image is not guessed at.
	Harness string `json:"harness,omitempty"`
	Vendor  string `json:"vendor,omitempty"`
	// Externals is an adapter's declared externals, verbatim.
	Externals []ExternalRef `json:"externals,omitempty"`
	// ServedBy names the adapter node whose process serves this one.
	ServedBy string `json:"servedBy,omitempty"`
	// Phase is a conversation's status.phase.
	Phase string `json:"phase,omitempty"`
	// RuntimePod is a conversation's current pod, as a pod id.
	RuntimePod string `json:"runtimePod,omitempty"`
}

// Edge is one directed wiring reference.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Kind labels why the edge exists. Model: feeds | answers | posts |
	// served-by | uses | runs-on | opened | capability | escalates-to |
	// invokes. Components: sends | calls.
	//
	// capability: a Pipeline or Coordinator naming an AgentCapability instead
	// of inlining it. escalates-to: a Coordinator's channelRefs — opened only
	// on escalation, never an ordinary post. invokes: a Coordinator's
	// agents[] entry, to the AgentCapability or nested Coordinator it names.
	Kind string `json:"kind"`
	// Dangling marks a reference to an object that does not exist — drawn as a
	// broken edge to a placeholder rather than silently omitted.
	Dangling bool `json:"dangling,omitempty"`

	// Traffic is the windowed activity on this edge, from recorded hops. Nil
	// means NO EVENTS in the window — rendered as visibly idle, which is a
	// different statement from "this edge does not exist".
	Traffic *EdgeTraffic `json:"traffic,omitempty"`
}

// EdgeTraffic is what actually moved along an edge.
type EdgeTraffic struct {
	Events       int     `json:"events"`
	Errors       int     `json:"errors"`
	RatePerMin   float64 `json:"ratePerMin"`
	P50LatencyMs int64   `json:"p50LatencyMs,omitempty"`
	MaxLatencyMs int64   `json:"maxLatencyMs,omitempty"`
	LastTS       string  `json:"lastTs,omitempty"`
	// Unconfirmed: the manager enqueued and no adapter confirmed delivery.
	// Rendered distinctly from success — adapter reporting is optional, and an
	// adapter that reports nothing must not look like one that delivered.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
}

// Topology is the whole graph, ready to render.
type Topology struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
	// WindowSeconds is the traffic window these rates were computed over.
	WindowSeconds float64 `json:"windowSeconds,omitempty"`
	// EventNodeKind maps the ACTIVITY vocabulary onto graph node ids, so the
	// browser can animate a live event without a second naming scheme. It is
	// served rather than hardcoded in the SPA because the manager owns the
	// vocabulary and this is the one place the two meet.
	EventNodeKinds map[string]string `json:"eventNodeKinds"`

	// Components are the facts the Components view is drawn from: one per
	// component the repository builds, plus the systems outside. Their ids
	// are `<activity node kind>/<name>` wherever the activity vocabulary names
	// one, so a hop's endpoint IS a component id with no translation.
	Components []Component `json:"components"`
	// ComponentEdges are the component relationships DECLARED somewhere:
	// an adapter and the externals it faces. Architecture edges (the manager
	// to its adapters, the pod's sidecars) are the view's to draw.
	ComponentEdges []Edge `json:"componentEdges"`
	// Pods are the facts the Infrastructure view is drawn from.
	Pods []Pod `json:"pods"`
	// Hops is every windowed hop, in the activity vocabulary, so each view
	// credits traffic with the same mapping it animates a live hop with.
	Hops []EdgeStat `json:"hops"`
}

// eventNodeKinds translates an activity event's node kind to a resource plural.
// The manager names nodes in singular-ish kebab ("signal-source"); the graph
// keys on resource plurals. Anything unmapped (manager, conversation) is not a
// wiring node and animates nothing.
var eventNodeKinds = map[string]string{
	"signal-adapter":  kindSignalAdapters,
	"signal-source":   kindSignalSources,
	"pipeline":        kindPipelines,
	"profile":         kindAgentProfiles,
	"runtime":         kindAgentRuntimes,
	"channel":         kindChannels,
	"channel-adapter": kindChannelAdapters,
	"toolset":         kindMCPToolsets,
	"mcp-config":      kindMCPConfigs,
	"conversation":    kindConversations,
	"coordinator":     kindCoordinators,
	"capability":      kindAgentCapabilities,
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
func (a *API) applyTraffic(t *Topology, stats []EdgeStat, window time.Duration) {
	merged := map[string]*EdgeTraffic{}
	credit := func(id string, s *EdgeStat) {
		cur := merged[id]
		if cur == nil {
			cur = &EdgeTraffic{}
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
	link := func(a, b string, s *EdgeStat) bool {
		if id, ok := drawn[a+"|"+b]; ok {
			credit(id, s)
			return true
		}
		return false
	}

	for i := range stats {
		s := &stats[i]
		for _, pair := range a.wiringPairs(s.From, s.To) {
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
		t.Hops = []EdgeStat{}
	}
	addObservedComponents(t, stats)
}

// wiringPairs resolves one hop's endpoints into the wiring node pairs it may
// have crossed, most direct first. The caller credits the first one drawn.
func (a *API) wiringPairs(from, to NodeRef) [][2]string {
	fromID, fromOK := a.wiringNode(from)
	toID, toOK := a.wiringNode(to)

	var out [][2]string
	if fromOK && toOK {
		out = append(out, [2]string{fromID, toID})
	}
	// One endpoint is a conversation (ops, inbound) with no edge of its own to
	// the other. Credit its pipeline: that is the wiring the movement
	// travelled, and the conversation view shows the per-conversation detail.
	if fromOK && to.Kind == "conversation" {
		if route := a.routeNodeOfConversation(to.Name); route != "" {
			out = append(out, [2]string{fromID, route})
		}
	}
	if toOK && from.Kind == "conversation" {
		if route := a.routeNodeOfConversation(from.Name); route != "" {
			out = append(out, [2]string{route, toID})
		}
	}
	return out
}

// wiringNode maps an activity node reference to a graph node id.
func (a *API) wiringNode(n NodeRef) (string, bool) {
	kind, ok := eventNodeKinds[n.Kind]
	if !ok || n.Name == "" {
		return "", false
	}
	return nodeID(kind, n.Name), true
}

// pipelineOfConversation attributes a conversation, cached per request-ish by
// the cheapness of the underlying list.
func (a *API) pipelineOfConversation(name string) string {
	conv := a.cache.Get(kindConversations, name)
	if conv == nil {
		return ""
	}
	return AttributePipeline(conv, a.cache.List(kindPipelines))
}

// routeNodeOfConversation names the drawn node a conversation's traffic is
// credited to: its Pipeline, else the Coordinator that opened it, else — for
// a member a Coordinator invoked — the capability (or nested Coordinator) the
// invocation named. "" when it can be attributed to none, never a guess.
func (a *API) routeNodeOfConversation(name string) string {
	conv := a.cache.Get(kindConversations, name)
	if conv == nil {
		return ""
	}
	return routeNode(conv, a.cache.List(kindPipelines), a.cache.List(kindCoordinators), a.cache.List(kindConversations))
}

func routeNode(conv *Object, pipelines, coordinators, conversations []*Object) string {
	if p := AttributePipeline(conv, pipelines); p != "" {
		return nodeID(kindPipelines, p)
	}
	if co := AttributeCoordinator(conv, coordinators); co != "" {
		return nodeID(kindCoordinators, co)
	}
	return memberTargetNode(conv, coordinators, conversations)
}

// memberTargetNode resolves a member conversation to the agents[] entry that
// invoked it: the parent's Coordinator names the entry, and the entry names
// the AgentCapability (or nested Coordinator) it runs. A member invoked by a
// member reads the nearer parent's own coordinatorRef, which createMember sets
// only when the entry nested a Coordinator — exactly the one that holds the
// next entries.
func memberTargetNode(conv *Object, coordinators, conversations []*Object) string {
	causedBy := conversationView(conv).Spec.CausedBy
	if causedBy == nil || causedBy.Parent == "" || causedBy.Entry == "" {
		return ""
	}
	parent := conversationByUID(conversations, causedBy.Parent)
	if parent == nil {
		return ""
	}
	coName := AttributeCoordinator(parent, coordinators)
	if coName == "" {
		return ""
	}
	co := coordinatorByName(coordinators, coName)
	if co == nil {
		return ""
	}
	for _, entry := range decodeSpec[coordinatorSpec](co.Spec).Agents {
		if entry.Name == causedBy.Entry {
			return agentEntryTargetNode(entry)
		}
	}
	return ""
}

func conversationByUID(conversations []*Object, uid string) *Object {
	for _, o := range conversations {
		if o.Metadata.UID == uid {
			return o
		}
	}
	return nil
}

func coordinatorByName(coordinators []*Object, name string) *Object {
	for _, co := range coordinators {
		if co.Metadata.Name == name {
			return co
		}
	}
	return nil
}

// agentEntryTargetNode resolves one Coordinator agents[] entry to the node it
// targets on the graph — a capability or a nested coordinator.
func agentEntryTargetNode(entry coordinatorAgentEntry) string {
	switch {
	case entry.CapabilityRef != nil && entry.CapabilityRef.Name != "":
		return nodeID(kindAgentCapabilities, entry.CapabilityRef.Name)
	case entry.CoordinatorRef != nil && entry.CoordinatorRef.Name != "":
		return nodeID(kindCoordinators, entry.CoordinatorRef.Name)
	}
	return ""
}

func nodeID(kind, name string) string { return kind + "/" + name }

// health reads the conditions the console cares about for a kind.
func health(obj *Object) (Health, string, string) {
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

func newNode(obj *Object) Node {
	h, reason, msg := health(obj)
	n := Node{
		ID: nodeID(obj.Kind, obj.Metadata.Name), Kind: obj.Kind, Name: obj.Metadata.Name,
		Health: h, Reason: reason, Message: msg, Bundle: bundleOf(obj), Icon: iconOf(obj),
	}
	switch obj.Kind {
	case kindChannelAdapters, kindSignalAdapters:
		spec := decodeSpec[adapterSpec](obj.Spec)
		n.Image, n.Externals = spec.Image, spec.Externals
		if spec.ServedBy != nil && spec.ServedBy.Name != "" {
			n.ServedBy = nodeID(kindChannelAdapters, spec.ServedBy.Name)
		}
	case kindAgentRuntimes:
		n.Image = decodeSpec[runtimeSpec](obj.Spec).Image
		n.Harness, n.Vendor = runtimeFacts(n.Image)
	case kindConversations:
		v := conversationView(obj)
		n.Phase = v.Status.Phase
		if v.Status.RuntimePod != "" {
			n.RuntimePod = nodeID(kindPods, v.Status.RuntimePod)
		}
	}
	return n
}

// chartLabel is Helm's own label naming the chart, and version, that rendered
// an object. The chart stamps it on every CR a bundle renders.
const chartLabel = "helm.sh/chart"

var chartVersion = regexp.MustCompile(`-v?[0-9]+\.[0-9]+\.[0-9]+.*$`)

// bundleOf reads the bundle that installed an object from its Helm label.
func bundleOf(obj *Object) string {
	return chartVersion.ReplaceAllString(obj.Metadata.Labels[chartLabel], "")
}

// knownRuntimes are the runtime images this repository builds, keyed by the
// image's last path segment. A derived image matches nothing and is shown
// with no harness and no vendor rather than a guessed one.
var knownRuntimes = map[string][2]string{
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
func missingNode(kind, name string) Node {
	return Node{
		ID: nodeID(kind, name), Kind: kind, Name: name, Health: HealthBad,
		Reason: "NotFound", Message: "referenced " + Singular[kind] + " " + name + " does not exist",
	}
}

// BuildTopology derives the graph from the cache.
func BuildTopology(c *Cache) Topology {
	nodes := map[string]Node{}
	var edges []Edge
	referenced := map[string]bool{}

	add := func(obj *Object) {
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
		kindSignalSources, kindChannels, kindAgentProfiles, kindAgentRuntimes,
		kindPipelines, kindChannelAdapters, kindSignalAdapters, kindMCPToolsets, kindMCPConfigs,
		kindConversations, kindAgentCapabilities, kindCoordinators,
	} {
		for _, obj := range c.List(kind) {
			add(obj)
		}
	}

	// adapter edges: a Channel/SignalSource names its serving implementation
	for _, kind := range []string{kindChannels, kindSignalSources} {
		adapterKind := kindChannelAdapters
		if kind == kindSignalSources {
			adapterKind = kindSignalAdapters
		}
		for _, obj := range c.List(kind) {
			spec := decodeSpec[servedSpec](obj.Spec)
			if spec.Adapter == "" {
				continue
			}
			// An adapter that does not exist is the diagnosable case: the
			// channel already reports Served=False, and the broken edge says
			// which name failed to resolve.
			exists := reference(adapterKind, spec.Adapter)
			edges = append(edges, Edge{
				From: nodeID(kind, obj.Metadata.Name), To: nodeID(adapterKind, spec.Adapter),
				Kind: "served-by", Dangling: !exists,
			})
		}
	}

	// wiring edges: sources → pipeline → profile, pipeline → channels
	for _, obj := range c.List(kindPipelines) {
		spec := decodeSpec[pipelineSpec](obj.Spec)
		pid := nodeID(kindPipelines, obj.Metadata.Name)
		for _, ref := range spec.SignalSourceRefs {
			exists := reference(kindSignalSources, ref.Name)
			edges = append(edges, Edge{From: nodeID(kindSignalSources, ref.Name), To: pid, Kind: "feeds", Dangling: !exists})
		}
		for _, ref := range spec.ChannelRefs {
			exists := reference(kindChannels, ref.Name)
			edges = append(edges, Edge{From: pid, To: nodeID(kindChannels, ref.Name), Kind: "posts", Dangling: !exists})
		}
		// capability edges: either ONE edge to the AgentCapability this route
		// references, or — inlined — the same edges drawn directly from the
		// Pipeline, exactly as before capabilityRef existed. The two are
		// mutually exclusive on the CRD, so never both.
		if spec.CapabilityRef != nil && spec.CapabilityRef.Name != "" {
			exists := reference(kindAgentCapabilities, spec.CapabilityRef.Name)
			edges = append(edges, Edge{From: pid, To: nodeID(kindAgentCapabilities, spec.CapabilityRef.Name), Kind: "capability", Dangling: !exists})
		} else {
			edges = append(edges, capabilityEdges(reference, c, pid, agentCapabilitySpec{
				ProfileRef: spec.ProfileRef, RuntimeRef: spec.RuntimeRef,
				Toolsets: spec.Toolsets, MCPConfigs: spec.MCPConfigs,
			})...)
		}
	}

	// an AgentCapability draws its OWN declared edges regardless of whether
	// anything references it — an unwired one is still fully described, and
	// the reference() calls above mark it referenced when something is.
	for _, obj := range c.List(kindAgentCapabilities) {
		spec := decodeSpec[agentCapabilitySpec](obj.Spec)
		edges = append(edges, capabilityEdges(reference, c, nodeID(kindAgentCapabilities, obj.Metadata.Name), spec)...)
	}

	// Coordinator: claims sources like a Pipeline, its OWN capability is
	// either inlined or referenced exactly like a Pipeline's, its channels are
	// escalation-only (never an ordinary post), and its agents[] are what it
	// may INVOKE — an ordinary AgentCapability member or a nested Coordinator.
	for _, obj := range c.List(kindCoordinators) {
		spec := decodeSpec[coordinatorSpec](obj.Spec)
		cid := nodeID(kindCoordinators, obj.Metadata.Name)
		for _, ref := range spec.SignalSourceRefs {
			exists := reference(kindSignalSources, ref.Name)
			edges = append(edges, Edge{From: nodeID(kindSignalSources, ref.Name), To: cid, Kind: "feeds", Dangling: !exists})
		}
		for _, ref := range spec.ChannelRefs {
			exists := reference(kindChannels, ref.Name)
			edges = append(edges, Edge{From: cid, To: nodeID(kindChannels, ref.Name), Kind: "escalates-to", Dangling: !exists})
		}
		if spec.AgentRef != nil && spec.AgentRef.Name != "" {
			exists := reference(kindAgentCapabilities, spec.AgentRef.Name)
			edges = append(edges, Edge{From: cid, To: nodeID(kindAgentCapabilities, spec.AgentRef.Name), Kind: "capability", Dangling: !exists})
		} else {
			edges = append(edges, capabilityEdges(reference, c, cid, spec.agentCapabilitySpec)...)
		}
		for _, entry := range spec.Agents {
			switch {
			case entry.CapabilityRef != nil && entry.CapabilityRef.Name != "":
				exists := reference(kindAgentCapabilities, entry.CapabilityRef.Name)
				edges = append(edges, Edge{From: cid, To: nodeID(kindAgentCapabilities, entry.CapabilityRef.Name), Kind: "invokes", Dangling: !exists})
			case entry.CoordinatorRef != nil && entry.CoordinatorRef.Name != "":
				exists := reference(kindCoordinators, entry.CoordinatorRef.Name)
				edges = append(edges, Edge{From: cid, To: nodeID(kindCoordinators, entry.CoordinatorRef.Name), Kind: "invokes", Dangling: !exists})
			}
		}
	}

	// pipeline/coordinator → conversation: what each route opened. A
	// conversation neither can be attributed to stands alone rather than on a
	// guess.
	pipelines := c.List(kindPipelines)
	coordinators := c.List(kindCoordinators)
	convs := c.List(kindConversations)
	for _, conv := range convs {
		if p := AttributePipeline(conv, pipelines); p != "" {
			edges = append(edges, Edge{From: nodeID(kindPipelines, p), To: nodeID(kindConversations, conv.Metadata.Name), Kind: "opened"})
		}
		if co := AttributeCoordinator(conv, coordinators); co != "" {
			edges = append(edges, Edge{From: nodeID(kindCoordinators, co), To: nodeID(kindConversations, conv.Metadata.Name), Kind: "opened"})
		}
		// A member the Coordinator invoked was opened by the capability its
		// entry names, which is what carries the member's run, model and tool
		// activity onto that capability's own edges.
		if node := memberTargetNode(conv, coordinators, convs); node != "" {
			edges = append(edges, Edge{From: node, To: nodeID(kindConversations, conv.Metadata.Name), Kind: "opened"})
		}
	}

	// live activity per pipeline
	for pid, counts := range activityByPipeline(c) {
		if n, ok := nodes[pid]; ok {
			n.Active, n.Recent = counts.active, counts.recent
			nodes[pid] = n
		}
	}

	// Detached = nothing wires it. For a SignalSource that is the
	// signal-dropping state the Wired condition already reports; drawing it
	// off to the side is what makes it findable without kubectl. For an
	// AgentCapability it is the ORDINARY state of one that exists only to be
	// referenced — distinct from Health, which comes solely from its own
	// Ready condition (a capability with a dangling profileRef is unwired
	// AND misconfigured; one nobody has wired yet is unwired and fine).
	// Pipelines and Coordinators are never candidates: they are routes,
	// addressed directly, never themselves the referenced end.
	out := make([]Node, 0, len(nodes))
	for id, n := range nodes {
		if n.Kind == kindSignalSources || n.Kind == kindChannels || n.Kind == kindAgentCapabilities {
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
	t := Topology{Nodes: out, Edges: edges, Hops: []EdgeStat{}}
	buildComponents(c, &t)
	return t
}

func sortEdges(edges []Edge) {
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
func resolvedRuntime(c *Cache, runtimeRef *Ref, profileName string) string {
	if runtimeRef != nil && runtimeRef.Name != "" {
		return runtimeRef.Name
	}
	if p := c.Get(kindAgentProfiles, profileName); p != nil {
		if name := decodeSpec[profileSpec](p.Spec).RuntimeRef.Name; name != "" {
			return name
		}
	}
	if c.Get(kindAgentRuntimes, "default") != nil {
		return "default"
	}
	return ""
}

// capabilityEdges draws the edges an AgentCapabilitySpec's own fields
// declare, from ownerID — used for a Pipeline's or Coordinator's INLINE
// capability, and for an AgentCapability's own spec (always, whether or not
// anything references it).
func capabilityEdges(reference func(kind, name string) bool, c *Cache, ownerID string, spec agentCapabilitySpec) []Edge {
	var edges []Edge
	if spec.ProfileRef.Name != "" {
		exists := reference(kindAgentProfiles, spec.ProfileRef.Name)
		edges = append(edges, Edge{From: ownerID, To: nodeID(kindAgentProfiles, spec.ProfileRef.Name), Kind: "answers", Dangling: !exists})
	}
	if spec.Toolsets != nil {
		for _, ref := range spec.Toolsets.Refs {
			exists := reference(kindMCPToolsets, ref.Name)
			edges = append(edges, Edge{From: ownerID, To: nodeID(kindMCPToolsets, ref.Name), Kind: "uses", Dangling: !exists})
		}
	}
	if spec.MCPConfigs != nil {
		for _, ref := range spec.MCPConfigs.Refs {
			exists := reference(kindMCPConfigs, ref.Name)
			edges = append(edges, Edge{From: ownerID, To: nodeID(kindMCPConfigs, ref.Name), Kind: "uses", Dangling: !exists})
		}
	}
	// runs-on: what EXECUTES the capability. Execution is wiring, so the edge
	// starts at the owner and never at the profile.
	if name := resolvedRuntime(c, spec.RuntimeRef, spec.ProfileRef.Name); name != "" {
		exists := reference(kindAgentRuntimes, name)
		edges = append(edges, Edge{From: ownerID, To: nodeID(kindAgentRuntimes, name), Kind: "runs-on", Dangling: !exists})
	}
	return edges
}

type activityCount struct{ active, recent int }

// activityByPipeline counts conversations per Pipeline AND Coordinator node:
// active = currently inflight, recent = every attributed conversation still
// present. A conversation keys the map by whichever one resolves —
// AttributePipeline for a Pipeline-opened conversation, coordinatorRootOf for
// one a Coordinator caused, directly or through a member.
func activityByPipeline(c *Cache) map[string]activityCount {
	out := map[string]activityCount{}
	pipelines := c.List(kindPipelines)
	coordinators := c.List(kindCoordinators)
	convs := c.List(kindConversations)
	byName := make(map[string]*Object, len(convs))
	for _, conv := range convs {
		byName[conv.Metadata.Name] = conv
		// causedBy.parent holds the parent's system ID (conversation-identity).
		if conv.Metadata.UID != "" {
			byName[conv.Metadata.UID] = conv
		}
	}
	for _, conv := range convs {
		var id string
		if pipeline := AttributePipeline(conv, pipelines); pipeline != "" {
			id = nodeID(kindPipelines, pipeline)
		} else if co := AttributeCoordinator(coordinatorRootOf(conv, byName), coordinators); co != "" {
			id = nodeID(kindCoordinators, co)
		}
		if id == "" {
			continue
		}
		counts := out[id]
		counts.recent++
		if conversationView(conv).Status.Inflight != nil {
			counts.active++
		}
		out[id] = counts
	}
	return out
}

// coordinatorRootOf walks a conversation's causedBy chain to the uncaused
// root, mirroring the browser's own walk (tree.ts's rootNameOf) — a member
// counts toward the SAME Coordinator node its root does, since AttributeCoordinator
// only ever resolves on the root that actually carries coordinatorRef.
//
// A parent missing from byName (predates the cache, or since deleted) or a
// cycle (which the manager itself already refuses to create) stops the walk
// at the conversation last found, which is never a Coordinator's root and so
// resolves to "" — unattributed rather than guessed.
func coordinatorRootOf(conv *Object, byName map[string]*Object) *Object {
	cur := conv
	seen := map[string]bool{}
	for {
		name := cur.Metadata.Name
		if seen[name] {
			return cur
		}
		seen[name] = true
		parentName := conversationView(cur).Spec.CausedBy
		if parentName == nil || parentName.Parent == "" {
			return cur
		}
		parent, ok := byName[parentName.Parent]
		if !ok {
			return cur
		}
		cur = parent
	}
}

// LabelPipeline is honored when present, but nothing in this system writes it.
const LabelPipeline = "agentops.dev/pipeline"

// AttributePipeline maps a Conversation back to the Pipeline that originated
// it, and returns "" when that cannot be established.
//
// A Conversation now RECORDS its origin in spec.pipelineRef, so the usual
// answer is a read, not a guess. That matters most where inference was weakest:
// a shared signal source fans out to several pipelines, and two of them with
// the same profile and channels used to be indistinguishable here — both
// conversations showed as unattributed.
//
// The fallback below is for conversations that predate the field, and it is
// inference: the profile must match and the pipeline's channels must all be
// bound (the router appends the originating channel, so the conversation's set
// can be a superset). An exact channel-set match wins over a subset match;
// genuine ambiguity returns "" rather than guessing, and the UI shows the
// conversation as unattributed. Re-wiring a pipeline detaches its older
// conversations from the fallback — honest, since they were started by wiring
// that no longer exists — while a recorded ref keeps naming the pipeline it
// really came from.
func AttributePipeline(conv *Object, pipelines []*Object) string {
	view := conversationView(conv)
	if view.Spec.PipelineRef != nil && view.Spec.PipelineRef.Name != "" {
		for _, p := range pipelines {
			if p.Metadata.Name == view.Spec.PipelineRef.Name {
				return p.Metadata.Name
			}
		}
		// The pipeline is gone (or not visible). The conversation still came
		// from it, but naming something the reader cannot open is worse than
		// showing it unattributed — and the binding-based fallback would be
		// answering a question the ref already answered.
		return ""
	}
	if name := conv.Metadata.Labels[LabelPipeline]; name != "" {
		for _, p := range pipelines {
			if p.Metadata.Name == name {
				return name
			}
		}
	}
	convChannels := map[string]bool{}
	for _, ref := range view.Spec.ChannelRefs {
		convChannels[ref.Name] = true
	}
	var exact, subset []string
	for _, p := range pipelines {
		spec := decodeSpec[pipelineSpec](p.Spec)
		if spec.ProfileRef.Name != view.Spec.ProfileRef.Name {
			continue
		}
		covered := true
		for _, ref := range spec.ChannelRefs {
			if !convChannels[ref.Name] {
				covered = false
				break
			}
		}
		if !covered {
			continue
		}
		if len(spec.ChannelRefs) == len(convChannels) {
			exact = append(exact, p.Metadata.Name)
		} else {
			subset = append(subset, p.Metadata.Name)
		}
	}
	if len(exact) == 1 {
		return exact[0]
	}
	if len(exact) == 0 && len(subset) == 1 {
		return subset[0]
	}
	return ""
}

// AttributeCoordinator maps a Conversation back to the Coordinator it is the
// ROOT of, or "" when it is not one.
//
// No fallback: every Coordinator-rooted conversation records
// spec.coordinatorRef at creation (there is no predating generation to infer
// for, unlike AttributePipeline), so this is a direct read.
//
// It does NOT check the live Coordinator list. coordinatorRef is provenance,
// snapshotted once, and SHALL survive the Coordinator being edited or
// deleted — the same guarantee escalate() and the budget snapshot already
// have. Requiring the Coordinator to still exist silently wiped attribution
// for a perfectly ordinary case: a Coordinator removed or renamed after it
// opened conversations that are still running or still worth reading.
func AttributeCoordinator(conv *Object, coordinators []*Object) string {
	ref := conversationView(conv).Spec.CoordinatorRef
	if ref == nil || ref.Name == "" {
		return ""
	}
	return ref.Name
}
