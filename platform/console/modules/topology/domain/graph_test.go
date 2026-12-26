package domain

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/contract"
)

func findNode(topo contract.Topology, kind, name string) *contract.Node {
	for i := range topo.Nodes {
		if topo.Nodes[i].Kind == kind && topo.Nodes[i].Name == name {
			return &topo.Nodes[i]
		}
	}
	return nil
}

func hasEdge(topo contract.Topology, from, to string) *contract.Edge {
	for i := range topo.Edges {
		if topo.Edges[i].From == from && topo.Edges[i].To == to {
			return &topo.Edges[i]
		}
	}
	return nil
}

func TestTopologyHealthyPipelineRendersConnected(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("signalsources", "cron", "1", `{"adapter":"cron"}`,
			`{"conditions":[{"type":"Served","status":"True"},{"type":"Wired","status":"True"}]}`),
		coretest.Obj("signaladapters", "cron", "1", `{"image":"x"}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("channels", "tg", "1", `{"adapter":"telegram"}`, coretest.Cond("Served", "True", "")),
		coretest.Obj("channels", "console", "1", `{"adapter":"console"}`, coretest.Cond("Served", "True", "")),
		coretest.Obj("channeladapters", "telegram", "1", `{"image":"x"}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("channeladapters", "console", "1", `{"image":"x"}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("agentprofiles", "ops", "1", `{"runtimeRef":{"name":"claude"}}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("pipelines", "nightly", "1",
			`{"signalSourceRefs":[{"name":"cron"}],"channelRefs":[{"name":"tg"},{"name":"console"}],"profileRef":{"name":"ops"}}`,
			coretest.Cond("Ready", "True", "")),
	)
	topo := BuildTopology(c, nil)

	for _, tc := range []struct {
		kind, name string
		want       kernel.Health
	}{
		{"signalsources", "cron", kernel.HealthOK}, {"pipelines", "nightly", kernel.HealthOK},
		{"channels", "tg", kernel.HealthOK}, {"channels", "console", kernel.HealthOK},
		// the profile asserts no health — nothing writes its conditions
		{"agentprofiles", "ops", kernel.HealthNone},
	} {
		n := findNode(topo, tc.kind, tc.name)
		if n == nil || n.Health != tc.want {
			t.Fatalf("%s/%s health: want %s, got %+v", tc.kind, tc.name, tc.want, n)
		}
		if n.Detached {
			t.Fatalf("%s/%s should be wired into the graph", tc.kind, tc.name)
		}
	}
	for _, e := range [][2]string{
		{"signalsources/cron", "pipelines/nightly"},
		{"pipelines/nightly", "agentprofiles/ops"},
		{"pipelines/nightly", "channels/tg"},
		{"pipelines/nightly", "channels/console"},
		{"channels/tg", "channeladapters/telegram"},
		{"signalsources/cron", "signaladapters/cron"},
	} {
		if edge := hasEdge(topo, e[0], e[1]); edge == nil || edge.Dangling {
			t.Fatalf("edge %s -> %s missing or dangling: %+v", e[0], e[1], edge)
		}
	}
}

func TestTopologyUnclaimedSourceIsVisiblyDropped(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("signalsources", "orphan", "1", `{"adapter":"cron"}`,
			`{"conditions":[{"type":"Served","status":"True"},`+
				`{"type":"Wired","status":"False","reason":"NoPipeline","message":"no Ready Pipeline claims this source; signals are dropped"}]}`),
		coretest.Obj("signaladapters", "cron", "1", `{"image":"x"}`, coretest.Cond("Ready", "True", "")),
	)
	topo := BuildTopology(c, nil)
	n := findNode(topo, "signalsources", "orphan")
	if n == nil {
		t.Fatal("unclaimed source must still appear")
	}
	if n.Health != kernel.HealthBad {
		t.Fatalf("Wired=False must render unhealthy: %+v", n)
	}
	if !n.Detached {
		t.Fatal("a source no pipeline references is detached — that IS the state")
	}
	// the console shows the cluster's reason verbatim, it does not write one
	if n.Reason != "NoPipeline" || n.Message == "" {
		t.Fatalf("condition reason not surfaced: %+v", n)
	}
}

func TestTopologyUnservedAdapterReferenceIsDiagnosable(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("channels", "typo", "1", `{"adapter":"slak"}`,
			`{"conditions":[{"type":"Served","status":"False","reason":"NoAdapter","message":"no ChannelAdapter named slak"}]}`),
	)
	topo := BuildTopology(c, nil)
	ch := findNode(topo, "channels", "typo")
	if ch == nil || ch.Health != kernel.HealthBad || ch.Reason != "NoAdapter" {
		t.Fatalf("channel should carry Served=False: %+v", ch)
	}
	edge := hasEdge(topo, "channels/typo", "channeladapters/slak")
	if edge == nil || !edge.Dangling {
		t.Fatalf("reference to a missing adapter must render as a dangling edge: %+v", edge)
	}
	if placeholder := findNode(topo, "channeladapters", "slak"); placeholder == nil || placeholder.Reason != "NotFound" {
		t.Fatalf("missing adapter needs a placeholder node: %+v", placeholder)
	}
}

func TestTopologyHealthIsUnknownWithoutConditions(t *testing.T) {
	c := coretest.NewCache(t, coretest.Obj("pipelines", "fresh", "1", `{"profileRef":{"name":"p"}}`, "{}"))
	n := findNode(BuildTopology(c, nil), "pipelines", "fresh")
	if n == nil || n.Health != kernel.HealthUnknown {
		t.Fatalf("a pipeline with no conditions is unknown, not healthy: %+v", n)
	}
}

// AgentProfile and AgentRuntime have a conditions field that no reconciler
// writes. Rendering them as "unknown" would park a pending-looking node on
// every graph forever, so they report no health instead — a distinction the
// live cluster made obvious.
func TestKindsThatAssertNoHealthRenderNeutral(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("agentprofiles", "k8s-engineer", "1", `{"runtimeRef":{"name":"default"}}`, ""),
		coretest.Obj("pipelines", "p", "1", `{"profileRef":{"name":"k8s-engineer"}}`, coretest.Cond("Ready", "True", "")),
	)
	topo := BuildTopology(c, nil)
	profile := findNode(topo, "agentprofiles", "k8s-engineer")
	if profile == nil || profile.Health != kernel.HealthNone {
		t.Fatalf("a profile asserts no health: %+v", profile)
	}
	if profile.Reason != "" {
		t.Fatalf("no health means nothing to explain: %+v", profile)
	}
}

// A Pipeline's icon reaches the graph as it reaches the list: verbatim, and
// only where one is declared.
func TestTopologyPublishesThePipelineIcon(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("pipelines", "iconed", "1", `{"profileRef":{"name":"p"},"icon":"aops:kubernetes"}`, "{}"),
		coretest.Obj("pipelines", "plain", "1", `{"profileRef":{"name":"p"}}`, "{}"),
	)
	topo := BuildTopology(c, nil)
	if got := findNode(topo, "pipelines", "iconed").Icon; got != "aops:kubernetes" {
		t.Fatalf("icon = %q, want aops:kubernetes", got)
	}
	if got := findNode(topo, "pipelines", "plain").Icon; got != "" {
		t.Fatalf("icon = %q, want none", got)
	}
}

// A Pipeline naming capabilityRef draws ONE edge to the AgentCapability, never
// the inline profile/toolset/runtime edges — the two are mutually exclusive on
// the CRD, and the capability itself carries the rest transitively.
func TestTopologyPipelineCapabilityRefDrawsOneEdge(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("agentprofiles", "ops", "1", `{}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("agentcapabilities", "shared", "1", `{"profileRef":{"name":"ops"}}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("pipelines", "viaref", "1", `{"capabilityRef":{"name":"shared"}}`, coretest.Cond("Ready", "True", "")),
	)
	topo := BuildTopology(c, nil)
	if e := hasEdge(topo, "pipelines/viaref", "agentcapabilities/shared"); e == nil || e.Kind != "capability" {
		t.Fatalf("pipeline -> capability edge missing: %+v", e)
	}
	if e := hasEdge(topo, "pipelines/viaref", "agentprofiles/ops"); e != nil {
		t.Fatalf("pipeline must not draw the inline profile edge when capabilityRef is set: %+v", e)
	}
	if e := hasEdge(topo, "agentcapabilities/shared", "agentprofiles/ops"); e == nil || e.Kind != "answers" {
		t.Fatalf("capability -> profile edge missing: %+v", e)
	}
	if n := findNode(topo, "agentcapabilities", "shared"); n == nil || n.Detached {
		t.Fatalf("a referenced capability must not be detached: %+v", n)
	}
}

// An AgentCapability nothing references is DETACHED (the ordinary state of a
// shareable object) but that is independent of its Health, which comes only
// from its own Ready condition.
func TestTopologyUnwiredCapabilityIsDistinctFromMisconfigured(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("agentcapabilities", "unused", "1", `{"profileRef":{"name":"ops"}}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("agentcapabilities", "broken", "1", `{"profileRef":{"name":"missing"}}`, coretest.Cond("Ready", "False", "MissingReference")),
	)
	topo := BuildTopology(c, nil)
	unused := findNode(topo, "agentcapabilities", "unused")
	if unused == nil || !unused.Detached || unused.Health != kernel.HealthOK {
		t.Fatalf("unused capability: want detached+ok, got %+v", unused)
	}
	broken := findNode(topo, "agentcapabilities", "broken")
	if broken == nil || !broken.Detached || broken.Health != kernel.HealthBad {
		t.Fatalf("broken, unreferenced capability: want detached+bad, got %+v", broken)
	}
}

// A Coordinator claims sources, escalates to channels (never an ordinary
// post), and invokes its agents[] entries — an AgentCapability member and a
// nested Coordinator alike.
func TestTopologyCoordinatorEdges(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("signalsources", "alerts", "1", `{"adapter":"cron"}`, coretest.Cond("Served", "True", "")),
		coretest.Obj("channels", "ops-room", "1", `{"adapter":"telegram"}`, coretest.Cond("Served", "True", "")),
		coretest.Obj("agentprofiles", "lead", "1", `{}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("agentcapabilities", "member-cap", "1", `{"profileRef":{"name":"lead"}}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("coordinators", "nested", "1", `{"profileRef":{"name":"lead"}}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("coordinators", "incident", "1",
			`{"signalSourceRefs":[{"name":"alerts"}],"channelRefs":[{"name":"ops-room"}],`+
				`"profileRef":{"name":"lead"},"agents":[`+
				`{"name":"triage","capabilityRef":{"name":"member-cap"},"description":"triage"},`+
				`{"name":"escalation","coordinatorRef":{"name":"nested"},"description":"nest"}]}`,
			coretest.Cond("Ready", "True", "")),
	)
	topo := BuildTopology(c, nil)
	if e := hasEdge(topo, "signalsources/alerts", "coordinators/incident"); e == nil || e.Kind != "feeds" {
		t.Fatalf("source -> coordinator feeds edge missing: %+v", e)
	}
	if e := hasEdge(topo, "coordinators/incident", "channels/ops-room"); e == nil || e.Kind != "escalates-to" {
		t.Fatalf("coordinator -> channel escalates-to edge missing: %+v", e)
	}
	if e := hasEdge(topo, "coordinators/incident", "agentprofiles/lead"); e == nil || e.Kind != "answers" {
		t.Fatalf("coordinator's own inline capability edge missing: %+v", e)
	}
	if e := hasEdge(topo, "coordinators/incident", "agentcapabilities/member-cap"); e == nil || e.Kind != "invokes" {
		t.Fatalf("coordinator -> member capability invokes edge missing: %+v", e)
	}
	if e := hasEdge(topo, "coordinators/incident", "coordinators/nested"); e == nil || e.Kind != "invokes" {
		t.Fatalf("coordinator -> nested coordinator invokes edge missing: %+v", e)
	}
	if n := findNode(topo, "coordinators", "incident"); n == nil || n.Detached {
		t.Fatalf("a coordinator must never be treated as a detached leaf: %+v", n)
	}
}

// A member a Coordinator invoked is opened by the capability its agents[]
// entry names, so the member's run, model and tool activity credit that
// capability's own edges — and a hop touching the member lands on the
// capability, never on nothing.
func TestMemberConversationIsOpenedByItsCapability(t *testing.T) {
	c := coretest.NewCache(t,
		coretest.Obj("agentprofiles", "lead", "1", `{}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("agentcapabilities", "member-cap", "1", `{"profileRef":{"name":"lead"}}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("coordinators", "nested", "1", `{"profileRef":{"name":"lead"}}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("coordinators", "incident", "1",
			`{"profileRef":{"name":"lead"},"agents":[`+
				`{"name":"triage","capabilityRef":{"name":"member-cap"}},`+
				`{"name":"escalation","coordinatorRef":{"name":"nested"}}]}`,
			coretest.Cond("Ready", "True", "")),
		coretest.Obj("conversations", "root", "1", `{"coordinatorRef":{"name":"incident"}}`, ""),
		coretest.Obj("conversations", "member-triage", "1", `{"causedBy":{"parent":"uid-root","entry":"triage"}}`, ""),
		coretest.Obj("conversations", "member-escalation", "1", `{"causedBy":{"parent":"uid-root","entry":"escalation"}}`, ""),
		coretest.Obj("conversations", "orphan", "1", `{"causedBy":{"parent":"uid-gone","entry":"triage"}}`, ""),
	)
	topo := BuildTopology(c, nil)
	if e := hasEdge(topo, "agentcapabilities/member-cap", "conversations/member-triage"); e == nil || e.Kind != "opened" {
		t.Fatalf("capability -> member opened edge missing: %+v", e)
	}
	if e := hasEdge(topo, "coordinators/nested", "conversations/member-escalation"); e == nil || e.Kind != "opened" {
		t.Fatalf("nested coordinator -> member opened edge missing: %+v", e)
	}
	for _, e := range topo.Edges {
		if e.To == "conversations/orphan" {
			t.Fatalf("a member whose parent is gone attributes to none, got %+v", e)
		}
	}

	pairs := wiringPairs(c, kernel.NodeRef{Kind: "conversation", Name: "root"}, kernel.NodeRef{Kind: "conversation", Name: "member-triage"})
	if got := routeNodeOfConversation(c, "member-triage"); got != "agentcapabilities/member-cap" {
		t.Fatalf("member route node: got %q (pairs %v)", got, pairs)
	}
	// The invoke hop itself: coordinator -> capability, a drawn "invokes" edge.
	hop := wiringPairs(c, kernel.NodeRef{Kind: "coordinator", Name: "incident"}, kernel.NodeRef{Kind: "capability", Name: "member-cap"})
	if len(hop) == 0 || hop[0] != [2]string{"coordinators/incident", "agentcapabilities/member-cap"} {
		t.Fatalf("invoke hop must resolve to the drawn invokes edge, got %v", hop)
	}
}
