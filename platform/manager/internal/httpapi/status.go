// Manager introspection:
//
//	GET /status                     manager-internal runtime state
//	GET /pipelines/{name}/resolved  authoritative capability resolution
//
// THE BOUNDARY RULE: the manager exposes only what ONLY the manager knows. CR
// spec and status are read from the API server, with the API server's own RBAC,
// and are never proxied here — a manager that mirrors CRs becomes a second
// Kubernetes API with a second auth scope and its own staleness.
//
// What passes the rule, and why nothing else does:
//
//   - The OpQueue is in-memory BY DESIGN. Pending and claimed channel ops exist
//     in no Kubernetes object, so "is the queue backed up / is an adapter
//     claiming without completing" is unanswerable from outside this process.
//   - Runtime slots in use against the ceiling are counted from the live POD
//     list, not from status, for the same reason the admission gate is: a pod
//     stuck unschedulable or a lost status patch must not invent capacity.
//   - Cooldown state is per-source memory in this process.
//   - Capability resolution is manager LOGIC. A console that recomputed it
//     would eventually disagree with the one that runs, and the console's whole
//     claim is that it cannot disagree with the system.
package httpapi

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/dispatch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/metrics"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// LeaseName is the controller-runtime leader-election lease this manager holds
// — the LeaderElectionID from cmd/manager. Reading its holder answers "which
// replica is reconciling", a fact no CR of ours carries.
const LeaseName = controller.LeaderLeaseName

// statusResponse is the manager's own state. Deliberately carries no CR spec or
// status: everything here is process memory or a count over pods.
type statusResponse struct {
	Version string `json:"version,omitempty"`
	// Leader is the lease holder identity, "" when the lease is unreadable
	// (the manager is granted no lease read in some installs) — reported as
	// unknown rather than guessed.
	Leader string `json:"leader,omitempty"`
	Now    string `json:"now"`

	RuntimeSlots runtimeSlots `json:"runtimeSlots"`
	// MemberSlots is the members pool's own sibling of RuntimeSlots, same
	// shape, additive (separate-member-slot-pool design D-6): a Coordinator
	// member — a conversation an `invoke` created, CausedBy set — draws from
	// its own independent ceiling, never RuntimeSlots'.
	MemberSlots runtimeSlots `json:"members"`
	// Queues are per-adapter op depths with the identity of the oldest stuck
	// item — the "which one" that a metric label must never carry.
	Queues    []chat.QueueStat `json:"queues"`
	Cooldowns []cooldownStat   `json:"cooldowns"`
	// StorageOutage reports that context storage is being treated as
	// unavailable install-wide: work is HELD, not failed, and no runtime pods
	// are provisioned until it clears.
	//
	// The install-LEVEL answer to "why is nothing running". A queue that has
	// stopped moving is either full or storage-blocked, and RuntimeSlots alone
	// cannot tell those apart — which is exactly the ambiguity that made the
	// 2026-08-20 outage unreadable from outside.
	StorageOutage *storageOutage `json:"storageOutage,omitempty"`
}

type storageOutage struct {
	Since      string  `json:"since,omitempty"`
	ForSeconds float64 `json:"forSeconds"`
}

type runtimeSlots struct {
	// InUse counts POD-BACKED conversations, from the live pod list — the same
	// definition the admission gate uses, so /status and admission cannot
	// disagree about whether there is room.
	InUse int `json:"inUse"`
	Max   int `json:"max"`
	// Waiting counts conversations that need a runtime pod and hold none.
	Waiting int `json:"waiting"`
}

type cooldownStat struct {
	Source string `json:"source"`
	// Suppressed is how many fingerprints are currently within their cooldown
	// window. A suppressed lane looks exactly like an idle one on a graph;
	// this is what tells them apart.
	Suppressed int     `json:"suppressed"`
	WindowSecs float64 `json:"windowSeconds"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	convSlots, memberSlots, err := s.runtimeSlots(ctx)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	out := statusResponse{
		Version:      s.Version,
		Leader:       s.leaderIdentity(ctx),
		Now:          time.Now().UTC().Format(time.RFC3339Nano),
		RuntimeSlots: convSlots,
		MemberSlots:  memberSlots,
		Queues:       []chat.QueueStat{},
		Cooldowns:    []cooldownStat{},
	}
	if s.Ops != nil {
		out.Queues = s.Ops.Stats()
	}
	if open, since := s.breaker().Open(); open {
		o := &storageOutage{}
		if !since.IsZero() {
			o.Since = since.UTC().Format(time.RFC3339)
			o.ForSeconds = time.Since(since).Seconds()
		}
		out.StorageOutage = o
	}
	for _, st := range s.Cooldowns.Stats() {
		out.Cooldowns = append(out.Cooldowns, cooldownStat{Source: st.Source, Suppressed: st.Suppressed, WindowSecs: st.Window.Seconds()})
	}
	writeJSON(w, 200, out)
}

// leaderIdentity reads the leader-election lease holder. Best effort: the
// manager may not be granted leases in every install, and an unknown leader is
// reported as empty rather than as this replica.
func (s *Server) leaderIdentity(ctx context.Context) string {
	var lease coordinationv1.Lease
	// APIReader, not the cache: leader-election RBAC grants get/create/update on
	// leases, not list/watch, so a cached read would start an informer that is
	// forbidden and never syncs.
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: LeaseName}, &lease); err != nil {
		return ""
	}
	if lease.Spec.HolderIdentity == nil {
		return ""
	}
	return *lease.Spec.HolderIdentity
}

// isLeader reports whether THIS replica currently holds the leader-election
// Lease, for leaderProxyMiddleware's own gate on every accept-step endpoint
// still routed to the leader (async-command-bus D-11 retired the one
// /channel/ops used to need this for — OpQueue is bus-backed now, reachable
// correctly from any replica).
//
// ReplicaIdentity unset disables the check entirely (every existing test, and
// any Server wired with no leader election behind it) — that Server answers
// exactly as it always has. Once set, an UNREADABLE lease answers false, the
// same conservative direction leaderIdentity's own "best effort" takes:
// a replica that cannot tell whether it is the leader cannot safely serve a
// leader-only endpoint either, and the proxy/503-and-retry path already
// tolerates that.
//
// A PREFIX match, never a bare equality: controller-runtime's own
// leaderelection.NewResourceLock mints the Lease's HolderIdentity as
// os.Hostname() + "_" + a per-process uuid, while ReplicaIdentity is the bare
// hostname (main.go, deliberately — the claims this process writes need no
// relation to that uuid). An exact-equality check here never matched, even
// for the real leader, so every leader-gated poll 503'd forever: measured
// live in the system pack, where ensure-topic/send never completed for any
// channel. Hostnames are unique per pod, so a prefix match is exact enough.
func (s *Server) isLeader(ctx context.Context) bool {
	if s.ReplicaIdentity == "" {
		return true
	}
	holder := s.leaderIdentity(ctx)
	return holder == s.ReplicaIdentity || strings.HasPrefix(holder, s.ReplicaIdentity+"_")
}

// managerPodLabel is the Deployment's own pod-template label (chart
// deployment.yaml), used only to resolve the CURRENT leader's address so a
// non-leader can reverse-proxy a poll to it — never to select a target by
// identity, which leaderProxyTarget already does.
const managerPodLabel = "app.kubernetes.io/name"
const managerPodLabelValue = "agentops-manager"

// leaderProxyTarget resolves "host:port" for the pod currently holding the
// leader-election Lease, so leaderProxyMiddleware can reverse-proxy a
// non-leader's request to one of the endpoints still routed to the leader,
// instead of rejecting it. Empty when the leader is unknown, or its pod
// cannot be found with an IP yet.
//
// Every replica runs the identical image on the identical listen address, so
// the leader's port is simply this process's own (Server.Addr) — only the
// host differs.
func (s *Server) leaderProxyTarget(ctx context.Context) string {
	holder := s.leaderIdentity(ctx)
	if holder == "" {
		return ""
	}
	// controller-runtime mints the Lease holder as
	// os.Hostname()+"_"+a per-process uuid (isLeader's own comment). The pod
	// name is set as the Pod's hostname by Kubernetes for an ordinary
	// Deployment, so splitting on the LAST "_" recovers it.
	podName := holder
	if i := strings.LastIndex(holder, "_"); i > 0 {
		podName = holder[:i]
	}
	var pods corev1.PodList
	// The manager's own replicas run in CONTROL, never beside runtime pods.
	if err := s.Client.List(ctx, &pods, client.InNamespace(s.Namespaces.Control),
		client.MatchingLabels{managerPodLabel: managerPodLabelValue}); err != nil {
		return ""
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Name == podName && p.Status.PodIP != "" {
			return p.Status.PodIP + s.listenPort()
		}
	}
	return ""
}

// listenPort is this process's own ":<port>" (Server.Addr, e.g. ":8080"),
// identical on every replica of the same Deployment.
func (s *Server) listenPort() string {
	if i := strings.LastIndex(s.Addr, ":"); i >= 0 {
		return s.Addr[i:]
	}
	return ":8080"
}

// runtimeSlots counts capacity the way admission does: live pods against
// each pool's own ceiling, and conversations that want a pod and have none —
// split into the same two independent pools admission uses
// (separate-member-slot-pool design D-1/D-6): a Coordinator member, CausedBy
// set, counts against members; everything else, including a conversation
// this call could not read, counts against conversations.
func (s *Server) runtimeSlots(ctx context.Context) (conversations, members runtimeSlots, err error) {
	var pods corev1.PodList
	if err := s.Client.List(ctx, &pods, client.InNamespace(s.Namespaces.Conversations),
		client.MatchingLabels{runtimepod.LabelApp: runtimepod.LabelAppValue}); err != nil {
		return runtimeSlots{}, runtimeSlots{}, err
	}
	hasPod := map[string]bool{}
	inUse := map[bool]int{}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Status.Phase != corev1.PodRunning && p.Status.Phase != corev1.PodPending {
			continue
		}
		name := p.Labels[runtimepod.LabelConversation]
		hasPod[name] = true
		inUse[s.isMemberConversation(ctx, name)]++
	}
	convs, err := s.Conversations.List(ctx, state.ByAll, "")
	if err != nil {
		return runtimeSlots{}, runtimeSlots{}, err
	}
	// One Peek across the whole queue, not one per conversation (design
	// conversation-inputs-on-convoy-queues, D5) — PendingInputs' bus-based
	// replacement, computed once up front.
	pendingKeys, err := convinput.PendingKeys(ctx, s.Bus)
	if err != nil {
		return runtimeSlots{}, runtimeSlots{}, err
	}
	waiting := map[bool]int{}
	for i := range convs {
		c := &convs[i]
		if c.DeletionRequestedAt != nil || hasPod[c.Name] {
			continue
		}
		// A closed conversation is INERT (invariants.md: "no place in the FIFO
		// waiting set") — it can carry unpruned spec.inputs forever (an input
		// that arrived but was never processed before close), and the queue
		// check has no phase awareness by design, so this is the one caller
		// that must apply it. Left unchecked, every such conversation inflated
		// this count and the console's Queues page with conversations that
		// will never be dispatched again.
		if c.Phase == state.PhaseClosed {
			continue
		}
		if pendingKeys[c.Name] || c.Inflight != nil {
			waiting[c.CausedBy != nil]++
		}
	}
	conversations = runtimeSlots{InUse: inUse[false], Max: s.MaxActiveConversations, Waiting: waiting[false]}
	members = runtimeSlots{InUse: inUse[true], Max: s.MaxActiveMembers, Waiting: waiting[true]}
	return conversations, members, nil
}

// isMemberConversation looks up the conversation a live pod's label names
// and reports whether it is a Coordinator member — the same conservative
// reading admission's poolOf uses: a record this call cannot read counts as
// a plain conversation, never a member.
func (s *Server) isMemberConversation(ctx context.Context, name string) bool {
	conv, _, err := s.Conversations.Get(ctx, state.Key(name))
	return err == nil && conv.CausedBy != nil
}

// MetricsSample renders the same in-memory state /status reports into the
// gauge shape the Prometheus collector needs. ONE source, two renderings: a
// second sampler would be the second implementation this design exists to
// avoid.
func (s *Server) MetricsSample() metrics.Sample {
	ctx := context.Background()
	out := metrics.Sample{
		ConversationsInflight: map[string]int{},
		CooldownsActive:       map[string]int{},
	}
	if s.Ops != nil {
		for _, q := range s.Ops.Stats() {
			out.Queues = append(out.Queues, metrics.QueueSample{
				Adapter: q.Adapter, Queued: q.Queued, Claimed: q.Claimed,
				OldestQueuedAge: q.OldestQueuedAgeSecs, OldestClaimedAge: q.OldestClaimedAgeSecs,
			})
		}
	}
	if conv, mem, err := s.runtimeSlots(ctx); err == nil {
		out.RuntimeSlots = []metrics.SlotSample{
			{Pool: "conversations", InUse: conv.InUse, Max: conv.Max},
			{Pool: "members", InUse: mem.InUse, Max: mem.Max},
		}
	}
	for _, st := range s.Cooldowns.Stats() {
		out.CooldownsActive[st.Source] = st.Suppressed
	}
	// The install-level storage fact, straight from the breaker both edges
	// feed. This is where the "why is nothing running" answer lives: a queue
	// that has stopped moving is either full or storage-blocked, and these two
	// series are what tell an operator which without opening an object.
	if open, since := s.breaker().Open(); open {
		out.StorageOutage = true
		if !since.IsZero() {
			out.StorageOutageAge = time.Since(since).Seconds()
		}
	}
	// Pipelines are listed ONCE and matched per conversation: attributing each
	// conversation independently would list the pipeline set per row, on every
	// scrape.
	pipelines := chat.ReadyPipelines(ctx, s.Client, s.Namespaces.Control)
	if convs, err := s.Conversations.List(ctx, state.ByAll, ""); err == nil {
		for i := range convs {
			c := &convs[i]
			if c.Inflight == nil {
				continue
			}
			name := ""
			if p := chat.MatchPipeline(pipelines, c); p != nil {
				name = p.Name
			}
			out.ConversationsInflight[name]++
		}
	}
	return out
}

// ---- resolved capabilities ---------------------------------------------------

// resolvedResponse is what an agent routed by this pipeline may actually reach.
//
// AllowedTools is the WIRING's half of the allowlist. The runtime composes it
// with the agent definition's own `tools:` per Mode — that composition needs the
// repository checked out, which only the runtime has — so this is reported for
// what it is rather than as a final answer the manager cannot produce.
type resolvedResponse struct {
	Pipeline string `json:"pipeline"`
	Profile  string `json:"profile"`
	Runtime  string `json:"runtime,omitempty"`

	// AllowedTools is composed in ref order, concatenated with dedup. An empty
	// binding reports an EMPTY list, never a fallback: a pipeline that grants no
	// tools is a configuration, and inventing a default here would silently
	// widen it.
	AllowedTools []string `json:"allowedTools"`
	ToolsMode    string   `json:"toolsMode"`
	Toolsets     []string `json:"toolsets"`

	MCPConfigs []string `json:"mcpConfigs"`
	// MCPServers are the server keys after the later-wins overlay.
	MCPServers []string `json:"mcpServers"`

	// Unresolved names refs that resolve to nothing. Reported rather than
	// silently skipped: a missing toolset is why an agent cannot do the thing
	// its wiring says it can.
	Unresolved []string `json:"unresolved,omitempty"`
}

func (s *Server) handlePipelineResolved(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := r.PathValue("name")
	var p agentopsv1alpha1.Pipeline
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &p); err != nil {
		writeJSON(w, 404, map[string]string{"error": "unknown pipeline " + name})
		return
	}
	capability, err := dispatch.ResolveCapability(ctx, s.Reader, &p)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "pipeline " + name + ": capability does not resolve"})
		return
	}
	out := resolvedResponse{
		Pipeline:     p.Name,
		Profile:      capability.ProfileName(),
		ToolsMode:    dispatch.ToolsModeOf(capability.Toolsets),
		AllowedTools: []string{},
		Toolsets:     []string{},
		MCPConfigs:   []string{},
		MCPServers:   []string{},
	}

	var profile agentopsv1alpha1.AgentProfile
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: capability.ProfileName()}, &profile); err != nil {
		out.Unresolved = append(out.Unresolved, "AgentProfile/"+capability.ProfileName())
	} else {
		out.Runtime = s.pipelineRuntimeName(ctx, capability, &profile)
	}

	// Composed through the SAME function dispatch uses, over the same inputs.
	// Reimplementing composition here is the one thing this endpoint exists to
	// prevent — the console asks precisely so a second implementation cannot
	// drift from the one that runs.
	var byRef [][]string
	if capability.Toolsets != nil {
		for _, ref := range capability.Toolsets.Refs {
			out.Toolsets = append(out.Toolsets, ref.Name)
			var ts agentopsv1alpha1.MCPToolset
			if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: ref.Name}, &ts); err != nil {
				out.Unresolved = append(out.Unresolved, "MCPToolset/"+ref.Name)
				continue
			}
			byRef = append(byRef, ts.Spec.Tools)
		}
	}
	// dispatch composes it; this endpoint only splits the wire form back into a
	// list for the console. An empty binding stays an EMPTY list — a pipeline
	// granting no tools is a configuration, not a defect to paper over.
	if tools := dispatch.EffectiveAllowedTools(byRef); tools != "" {
		out.AllowedTools = strings.Split(tools, ",")
	}

	if capability.MCPConfigs != nil {
		seen := map[string]bool{}
		for _, ref := range capability.MCPConfigs.Refs {
			out.MCPConfigs = append(out.MCPConfigs, ref.Name)
			var cfg agentopsv1alpha1.MCPConfig
			if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: s.Namespaces.Control, Name: ref.Name}, &cfg); err != nil {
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
	writeJSON(w, 200, out)
}
