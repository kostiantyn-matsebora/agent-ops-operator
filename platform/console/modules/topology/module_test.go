package topology_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	conversations "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/contract"
)

// composed builds the topology module ALONE (or with a conversations contract)
// over objs and returns the core's handler with the services behind it.
func composed(t *testing.T, counts conversations.Counts, objs ...*kernel.Object) (http.Handler, *core.Services) {
	t.Helper()
	svc := coretest.Services(t, coretest.Config(), objs...)
	if err := topology.Compose(svc, counts); err != nil {
		t.Fatalf("compose: %v", err)
	}
	return svc.Handler(), svc //nolint:gocritic // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
}

func findNode(topo contract.Topology, kind, name string) *contract.Node {
	for i := range topo.Nodes {
		if topo.Nodes[i].Kind == kind && topo.Nodes[i].Name == name {
			return &topo.Nodes[i]
		}
	}
	return nil
}

func findComponent(topo contract.Topology, id string) *contract.Component {
	for i := range topo.Components {
		if topo.Components[i].ID == id {
			return &topo.Components[i]
		}
	}
	return nil
}

func trafficFixture() []*kernel.Object {
	return []*kernel.Object{
		coretest.Obj("pipelines", "k8s-ops", "1",
			`{"profileRef":{"name":"k8s-engineer"},"signalSourceRefs":[{"name":"cluster-events"}],`+
				`"channelRefs":[{"name":"console"}]}`,
			coretest.Cond("Ready", "True", "")),
		coretest.Obj("agentprofiles", "k8s-engineer", "1", `{"runtimeRef":{"name":"default"}}`, "{}"),
		coretest.Obj("agentruntimes", "default", "1", `{"image":"x:1"}`, "{}"),
		coretest.Obj("signalsources", "cluster-events", "1", `{"adapter":"k8s-events"}`, coretest.Cond("Served", "True", "")),
		coretest.Obj("signaladapters", "k8s-events", "1", `{"image":"x:1"}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("channels", "console", "1", `{"adapter":"console"}`, coretest.Cond("Served", "True", "")),
		coretest.Obj("channeladapters", "console", "1", `{"image":"x:1"}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("conversations", "chat-1", "1",
			`{"profileRef":{"name":"k8s-engineer"},"channelRefs":[{"name":"console"}]}`,
			`{"phase":"Idle"}`),
	}
}

// trafficOn renders the topology and returns event counts by drawn edge.
func trafficOn(t *testing.T, h http.Handler) map[string]int {
	t.Helper()
	rec := coretest.Do(h, "GET", "/api/topology/graph?windowSeconds=60", "")
	if rec.Code != 200 {
		t.Fatalf("topology: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Topology contract.Topology `json:"topology"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, e := range out.Topology.Edges {
		if e.Traffic != nil {
			got[e.From+"->"+e.To] = e.Traffic.Events
		}
	}
	return got
}

func TestEveryHopLightsTheEdgeItCrossed(t *testing.T) {
	h, svc := composed(t, nil, trafficFixture()...)
	now := time.Now().UTC()
	seq := 0
	emit := func(kind string, from, to *kernel.NodeRef, pipeline, conv string) {
		seq++
		svc.Activity.Add(kernel.ActivityEvent{
			Cursor: pad(seq), TS: now, Kind: kind, Status: "ok",
			From: from, To: to, Pipeline: pipeline, Conversation: conv,
		})
	}

	// the real order of a conversation, as the manager emits it
	emit("signal.received", &kernel.NodeRef{Kind: "signal-adapter", Name: "k8s-events"}, &kernel.NodeRef{Kind: "signal-source", Name: "cluster-events"}, "", "")
	emit("signal.claimed", &kernel.NodeRef{Kind: "signal-source", Name: "cluster-events"}, &kernel.NodeRef{Kind: "pipeline", Name: "k8s-ops"}, "k8s-ops", "")
	emit("run.dispatched", &kernel.NodeRef{Kind: "pipeline", Name: "k8s-ops"}, &kernel.NodeRef{Kind: "runtime", Name: "default"}, "k8s-ops", "chat-1")
	emit("run.completed", &kernel.NodeRef{Kind: "runtime", Name: "default"}, &kernel.NodeRef{Kind: "pipeline", Name: "k8s-ops"}, "k8s-ops", "chat-1")
	emit("channel.op.enqueued", &kernel.NodeRef{Kind: "conversation", Name: "chat-1"}, &kernel.NodeRef{Kind: "channel", Name: "console"}, "", "chat-1")
	emit("channel.op.completed", &kernel.NodeRef{Kind: "channel-adapter", Name: "console"}, &kernel.NodeRef{Kind: "channel", Name: "console"}, "", "chat-1")

	got := trafficOn(t, h)

	// 1. DIRECTION: the signal travelled adapter → source; the graph draws
	//    source → adapter. Undirected matching is what makes that edge light.
	if got["signalsources/cluster-events->signaladapters/k8s-events"] == 0 {
		t.Fatalf("served-by edge did not light for signal.received: %+v", got)
	}
	// the claim, which already worked
	if got["signalsources/cluster-events->pipelines/k8s-ops"] == 0 {
		t.Fatalf("feeds edge did not light: %+v", got)
	}
	// 2. The run lights the runtime edge, drawn from the Pipeline where the
	//    hop starts, and nothing through the profile.
	if got["pipelines/k8s-ops->agentruntimes/default"] == 0 {
		t.Fatalf("runs-on edge did not light for the run: %+v", got)
	}
	if got["pipelines/k8s-ops->agentprofiles/k8s-engineer"] != 0 {
		t.Fatalf("the run does not cross the profile: %+v", got)
	}
	// 3. NON-WIRING ENDPOINTS: an op names a conversation, which the wiring
	//    graph has no node for. It is credited to that conversation's pipeline.
	if got["pipelines/k8s-ops->channels/console"] == 0 {
		t.Fatalf("posts edge did not light for the channel op: %+v", got)
	}
	// ...and the adapter's delivery lights the channel's served-by edge
	if got["channels/console->channeladapters/console"] == 0 {
		t.Fatalf("channel served-by edge did not light for the delivery: %+v", got)
	}

	// Nothing invented: every lit edge is one the wiring actually contains.
	for id := range got {
		switch id {
		case "signalsources/cluster-events->signaladapters/k8s-events",
			"signalsources/cluster-events->pipelines/k8s-ops",
			"pipelines/k8s-ops->agentruntimes/default",
			"pipelines/k8s-ops->channels/console",
			"channels/console->channeladapters/console":
		default:
			t.Fatalf("traffic credited to an edge no hop crossed: %s", id)
		}
	}
}

// A hop that resolves to no wiring pair at all stays uncredited — inventing an
// edge for it would draw wiring that does not exist.
func TestUnattributableHopLightsNothing(t *testing.T) {
	h, svc := composed(t, nil, trafficFixture()...)
	svc.Activity.Add(kernel.ActivityEvent{
		Cursor: pad(1), TS: time.Now(), Kind: "conversation.created", Status: "ok",
		// a conversation nothing in the cache attributes, and the manager node
		From: &kernel.NodeRef{Kind: "manager", Name: "manager"}, To: &kernel.NodeRef{Kind: "conversation", Name: "ghost"},
	})
	if got := trafficOn(t, h); len(got) != 0 {
		t.Fatalf("an unattributable hop must credit no edge: %+v", got)
	}
}

func pad(n int) string {
	s := "0000000000000000" + itoa(n)
	return s[len(s)-16:]
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// 4.4: the graph carries all nine kinds and the capability edges, and health
// comes from conditions only.
func TestTopologyCarriesEveryKindAndCapabilityEdges(t *testing.T) {
	h, _ := composed(t, nil, coretest.Install()...)

	var out struct {
		Topology contract.Topology `json:"topology"`
	}
	coretest.GetJSON(t, h, "/api/topology/graph", &out)

	for _, want := range []struct{ kind, name string }{
		{"pipelines", "k8s-ops"}, {"agentprofiles", "k8s-engineer"}, {"agentruntimes", "default"},
		{"channels", "console"}, {"channeladapters", "console"},
		{"signalsources", "cluster-events"}, {"signaladapters", "k8s-events"},
		{"mcptoolsets", "observe"},
	} {
		if findNode(out.Topology, want.kind, want.name) == nil {
			t.Fatalf("node %s/%s missing from the graph", want.kind, want.name)
		}
	}
	kinds := map[string]int{}
	for _, e := range out.Topology.Edges {
		kinds[e.Kind]++
	}
	if kinds["uses"] == 0 || kinds["runs-on"] == 0 {
		t.Fatalf("capability + runtime edges missing: %+v", kinds)
	}
	if kinds["feeds"] == 0 || kinds["answers"] == 0 || kinds["posts"] == 0 || kinds["served-by"] == 0 {
		t.Fatalf("wiring edges missing: %+v", kinds)
	}
	// Every unresolvable ref is drawn as a broken edge to a placeholder rather
	// than silently omitted: the broken pipeline's profile and channel, and the
	// slack channel's missing adapter.
	broken := map[string]bool{}
	for _, e := range out.Topology.Edges {
		if e.Dangling {
			broken[e.To] = true
		}
	}
	for _, want := range []string{"agentprofiles/ghost", "channels/nowhere", "channeladapters/slack"} {
		if !broken[want] {
			t.Fatalf("missing broken edge to %s (got %v)", want, broken)
		}
	}
	if len(broken) != 3 {
		t.Fatalf("want exactly 3 dangling edges, got %v", broken)
	}
	// ...and each placeholder is on the graph, so the picture shows WHAT failed
	// to resolve instead of a hole
	if n := findNode(out.Topology, "agentprofiles", "ghost"); n == nil || n.Health != kernel.HealthBad {
		t.Fatalf("placeholder node missing: %+v", n)
	}
	// the unclaimed source renders detached — that IS its state
	if n := findNode(out.Topology, "signalsources", "orphan"); n == nil || !n.Detached {
		t.Fatalf("unclaimed source must render detached: %+v", n)
	}
}

// 4.4: traffic comes from RECORDED hops, and an edge with no events is idle
// rather than absent.
func TestTopologyTrafficComesFromActivity(t *testing.T) {
	h, svc := composed(t, nil, coretest.Install()...)
	now := time.Now().UTC()
	svc.Activity.Add(kernel.ActivityEvent{
		Cursor: "0000000000000001", TS: now, Kind: "signal.claimed", Status: "ok",
		From: &kernel.NodeRef{Kind: "signal-source", Name: "cluster-events"}, To: &kernel.NodeRef{Kind: "pipeline", Name: "k8s-ops"},
	})
	svc.Activity.Add(kernel.ActivityEvent{
		Cursor: "0000000000000002", TS: now, Kind: "signal.claimed", Status: "error",
		From: &kernel.NodeRef{Kind: "signal-source", Name: "cluster-events"}, To: &kernel.NodeRef{Kind: "pipeline", Name: "k8s-ops"},
	})

	var out struct {
		Topology contract.Topology `json:"topology"`
	}
	coretest.GetJSON(t, h, "/api/topology/graph?windowSeconds=60", &out)

	var feeds, posts *contract.Edge
	for i := range out.Topology.Edges {
		e := &out.Topology.Edges[i]
		if e.Kind == "feeds" && strings.HasSuffix(e.From, "cluster-events") {
			feeds = e
		}
		if e.Kind == "posts" && strings.HasSuffix(e.To, "console") {
			posts = e
		}
	}
	if feeds == nil || feeds.Traffic == nil {
		t.Fatalf("the fed edge should carry traffic: %+v", feeds)
	}
	if feeds.Traffic.Events != 2 || feeds.Traffic.Errors != 1 || feeds.Traffic.RatePerMin != 2 {
		t.Fatalf("edge traffic wrong: %+v", feeds.Traffic)
	}
	if posts == nil || posts.Traffic != nil {
		t.Fatalf("an edge with no events must be idle, not fabricated: %+v", posts)
	}
	if out.Topology.WindowSeconds != 60 {
		t.Fatalf("window not reported: %v", out.Topology.WindowSeconds)
	}
}

func TestHopsAreServedAndAModelIsKnownByItsCalls(t *testing.T) {
	image := "example/agentops-runtime-claude:1"
	h, svc := composed(t, nil,
		coretest.Obj("agentruntimes", "default", "1", `{"image":"`+image+`"}`, ""))
	svc.Activity.Add(kernel.ActivityEvent{
		Cursor: pad(1), TS: time.Now().UTC(), Kind: "model.call", Status: "ok",
		From: &kernel.NodeRef{Kind: "runtime-image", Name: image}, To: &kernel.NodeRef{Kind: "model", Name: "model-a"},
		RunID: "r1", Data: map[string]string{"tokensIn": "1200"},
	})
	rec := coretest.Do(h, "GET", "/api/topology/graph?windowSeconds=60", "")
	var out struct {
		Topology contract.Topology `json:"topology"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if m := findComponent(out.Topology, "model/model-a"); m == nil || m.Role != contract.RoleModel {
		t.Fatalf("a model named by a hop is a component: %+v", out.Topology.Components)
	}
	if len(out.Topology.Hops) != 1 || out.Topology.Hops[0].To.Name != "model-a" {
		t.Fatalf("the windowed hops are served in the activity vocabulary: %+v", out.Topology.Hops)
	}
	if c := findComponent(out.Topology, "runtime-image/"+image); c == nil {
		t.Fatal("a hop's endpoint is a component id as it stands")
	}

	rec = coretest.Do(h, "GET", "/api/topology/activity", "")
	var feed struct {
		Events []kernel.ActivityEvent `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &feed); err != nil {
		t.Fatal(err)
	}
	if len(feed.Events) != 1 || feed.Events[0].Data["tokensIn"] != "1200" {
		t.Fatalf("a hop's data reaches the browser: %s", rec.Body.String())
	}
}

// handleActivity (GET /api/activity) was wired as a route but never requested
// by any test in the suite.
func TestHandleActivityEndpoint(t *testing.T) {
	h, svc := composed(t, nil)
	svc.Activity.Add(kernel.ActivityEvent{Cursor: "0000000000000001", TS: time.Now(), Kind: "signal.claimed", Status: "ok"})

	var out struct {
		Events []kernel.ActivityEvent `json:"events"`
		Cursor string                 `json:"cursor"`
	}
	coretest.GetJSON(t, h, "/api/topology/activity", &out)
	if len(out.Events) != 1 || out.Events[0].Kind != "signal.claimed" {
		t.Fatalf("activity not served: %+v", out)
	}
	if out.Cursor == "" {
		t.Fatal("cursor must be reported so a client can page from it")
	}

	// the limit query param, and its clamp against a nonsense value
	rec := coretest.Do(h, "GET", "/api/topology/activity?limit=abc", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("an unparseable limit must fall back rather than fail: %d", rec.Code)
	}
}

// 3.2: the graph generalizes newNode's icon-setting past "pipelines" — every
// CRD-kind node carries its object's declared icon.
func TestTopologyNodesCarryDeclaredIconForEveryCRDKind(t *testing.T) {
	fixtures, objs := coretest.ElevenAuthoredKinds()
	h, _ := composed(t, nil, objs...)
	var graph contract.Graph
	coretest.GetJSON(t, h, "/api/topology/graph", &graph)
	topo := graph.Topology

	for _, f := range fixtures {
		n := findNode(topo, f.Kind, f.Name)
		if n == nil {
			t.Fatalf("%s/%s missing from the graph", f.Kind, f.Name)
		}
		if n.Icon != f.Icon {
			t.Fatalf("%s/%s node icon: got %q, want %q", f.Kind, f.Name, n.Icon, f.Icon)
		}
	}
}

func TestTopologyRoutesRequireAuthentication(t *testing.T) {
	svc := coretest.Services(t, coretest.Config())
	if err := topology.Compose(svc, nil); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/topology/graph", "/api/topology/activity"} {
		rec := httptest.NewRecorder()
		svc.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, http.NoBody)) //nolint:noctx // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: want 401, got %d", path, rec.Code)
		}
	}
}

// With the conversations module absent the graph still answers, carries no
// badges and names the module it could not read.
func TestTopologyComposesAloneAndNamesTheAbsentModule(t *testing.T) {
	h, svc := composed(t, nil, coretest.Install()...)
	if mods := svc.Registry.List().Modules; len(mods) != 1 || mods[0].ID != "topology" {
		t.Fatalf("modules = %+v", mods)
	}
	var g contract.Graph
	coretest.GetJSON(t, h, "/api/topology/graph", &g)
	if len(g.Unavailable) != 1 || g.Unavailable[0] != "conversations" {
		t.Fatalf("an absent conversations module must be named: %v", g.Unavailable)
	}
	if len(g.UnjoinedPipelines) != 0 {
		t.Fatalf("no unjoined list without the module: %v", g.UnjoinedPipelines)
	}
	if err := topology.Compose(svc, nil); err == nil {
		t.Fatal("composing twice must be refused")
	}
}

type fakeCounts struct{}

func (fakeCounts) RouteActivity() map[string]conversations.Activity {
	return map[string]conversations.Activity{"pipelines/k8s-ops": {Active: 1, Recent: 3}}
}

func (fakeCounts) UnjoinedPipelines(channel string) []string {
	return []string{"unjoined-for-" + channel}
}

// The badges and the unjoined list come from the conversations contract, and
// nowhere else.
func TestTopologyReadsBadgesFromTheConversationsContract(t *testing.T) {
	h, svc := composed(t, fakeCounts{}, coretest.Install()...)
	svc.Settings.AdoptChannels([]string{"console"})
	var g contract.Graph
	coretest.GetJSON(t, h, "/api/topology/graph", &g)
	if n := findNode(g.Topology, "pipelines", "k8s-ops"); n == nil || n.Active != 1 || n.Recent != 3 {
		t.Fatalf("the route node must carry the contract's counts: %+v", n)
	}
	if len(g.Unavailable) != 0 || len(g.UnjoinedPipelines) != 1 || g.UnjoinedPipelines[0] != "unjoined-for-console" {
		t.Fatalf("unjoined = %v, unavailable = %v", g.UnjoinedPipelines, g.Unavailable)
	}
	if g.ConsoleChannel != "console" {
		t.Fatalf("consoleChannel = %q", g.ConsoleChannel)
	}
}
