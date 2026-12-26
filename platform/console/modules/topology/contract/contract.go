// Package contract is the topology module's plain data: the wiring graph with
// its traffic, the components and the pods, as the browser receives them.
// Another component may import it; nothing else of the module.
package contract

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"

// Node is one vertex of the topology graph.
type Node struct {
	ID     string        `json:"id"`
	Kind   string        `json:"kind"` // resource plural
	Name   string        `json:"name"`
	Health kernel.Health `json:"health"`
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
	Externals []kernel.ExternalRef `json:"externals,omitempty"`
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
	Hops []kernel.EdgeStat `json:"hops"`
}

// Component roles. Where the activity vocabulary names a node kind the role IS
// that kind, so a hop's endpoint is a component id as it stands.
const (
	RoleManager        = "manager"
	RoleSignalAdapter  = "signal-adapter"
	RoleChannelAdapter = "channel-adapter"
	RoleRuntimeImage   = "runtime-image"
	RoleModel          = "model"
	RoleMCPServer      = "mcp-server"
	RoleExternal       = "external"
	RoleGateway        = "gateway"
	RoleContextSync    = "context-sync"
	RoleEgressProxy    = "egress-proxy"
	RoleHousekeeping   = "housekeeping"
	RoleRepository     = "repository"
	// RoleWorkload is a Deployment or CronJob the console recognises as none
	// of the above. Drawn rather than dropped: it runs in the namespace.
	RoleWorkload = "workload"
)

// Component is one node of the Components view.
type Component struct {
	// ID is `<role>/<name>`.
	ID   string `json:"id"`
	Role string `json:"role"`
	Name string `json:"name"`
	// Image is what the component runs, where one is known.
	Image string `json:"image,omitempty"`
	// Count is the pods running it now: a runtime image in three
	// conversation pods is ONE component with a count of three.
	Count int `json:"count"`
	// kernel.Health, Reason and Message come from the adapter CR's own condition for
	// an adapter, and are `none` for everything else — a component's pods
	// carry their own health, and the console adds no judgement of its own.
	Health  kernel.Health `json:"health"`
	Reason  string        `json:"reason,omitempty"`
	Message string        `json:"message,omitempty"`
	Bundle  string        `json:"bundle,omitempty"`
	// Implements lists the Model node ids this component carries: an
	// adapter's CR, the runtimes on an image, the MCPConfigs naming a server,
	// the profiles checking out a repository.
	Implements []string `json:"implements,omitempty"`
	// Workload is the Deployment or CronJob it runs as, as `<kind>/<name>`.
	Workload string `json:"workload,omitempty"`
	// ServedBy is the component whose process serves this one.
	ServedBy string `json:"servedBy,omitempty"`
	// ExternalKind is an external's declared kind: sender, api or kubernetes.
	ExternalKind string `json:"externalKind,omitempty"`
	// Harness and Vendor are a runtime image's, where this repository built it.
	Harness string `json:"harness,omitempty"`
	Vendor  string `json:"vendor,omitempty"`
	// URL is an MCP server's or a repository's address, as declared.
	URL string `json:"url,omitempty"`
}

// Pod is one node of the Infrastructure view.
type Pod struct {
	ID   string `json:"id"` // pods/<name>
	Name string `json:"name"`
	// Component is the component id this pod runs.
	Component string `json:"component,omitempty"`
	// ClusterNode is spec.nodeName. Empty while unscheduled.
	ClusterNode string `json:"clusterNode,omitempty"`
	Phase       string `json:"phase,omitempty"`
	// kernel.Health is from pod phase and container state alone.
	Health kernel.Health `json:"health"`
	Reason string        `json:"reason,omitempty"`
	// Conversation and Pipeline are a runtime pod's, as panel attributes.
	Conversation string      `json:"conversation,omitempty"`
	Pipeline     string      `json:"pipeline,omitempty"`
	Containers   []Container `json:"containers"`
}

// Container is one container of a pod, so a conversation pod can open into
// its agent and sidecars.
type Container struct {
	Name  string `json:"name"`
	Image string `json:"image,omitempty"`
	// Role is the component role this container is, on a runtime pod:
	// runtime-image, context-sync or egress-proxy.
	Role     string `json:"role,omitempty"`
	Ready    bool   `json:"ready"`
	Restarts int    `json:"restarts"`
}

// Badge is how many conversations one route node has opened: Active are in
// flight right now, Recent is every attributed conversation still present.
type Badge struct {
	Active int
	Recent int
}

// Graph is GET /api/topology/graph: the topology and what the browser needs to
// judge it.
type Graph struct {
	Topology Topology `json:"topology"`
	// ConsoleChannel is the Channel the console serves, "" until one resolves.
	ConsoleChannel string `json:"consoleChannel"`
	// UnjoinedPipelines are Ready pipelines whose channels exclude the console.
	UnjoinedPipelines []string            `json:"unjoinedPipelines"`
	Synced            map[string]bool     `json:"synced"`
	Stream            kernel.StreamHealth `json:"stream"`
	// OldestEvent tells the UI whether the requested window is inside what the
	// activity buffer can answer. Outside it, the view must say "unavailable"
	// (or switch to aggregates) rather than render a short window as a quiet one.
	OldestEvent      string `json:"oldestEvent"`
	MetricsAvailable bool   `json:"metricsAvailable"`
	// Unavailable names a module this answer could not read because it is not
	// composed: the nodes then carry no conversation badges, and the answer says so.
	Unavailable []string `json:"unavailable,omitempty"`
}

// Activity is GET /api/topology/activity: recent hops from the one activity
// connection.
type Activity struct {
	Events []kernel.ActivityEvent `json:"events"`
	Cursor string                 `json:"cursor"`
	Stream kernel.StreamHealth    `json:"stream"`
}
