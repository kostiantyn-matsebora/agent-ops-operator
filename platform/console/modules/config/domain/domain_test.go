package domain

import (
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
)

func hasInbound(refs []contract.InboundRef, kind, name, field string) bool {
	for _, r := range refs {
		if r.Kind == kind && r.Name == name && r.Field == field {
			return true
		}
	}
	return false
}

// The coordination kinds are referenced from Pipelines and Coordinators, and
// each pointer shape gets its own row in the detail view's "used by" panel.
func TestInboundRefsCoverCoordinationPointers(t *testing.T) {
	pipeline := coretest.Obj("pipelines", "p", "1", `{"capabilityRef":{"name":"cap"},"signalSourceRefs":[{"name":"src"}]}`, "{}")
	coord := coretest.Obj("coordinators", "co", "1", `{
		"profileRef":{"name":"prof"},
		"signalSourceRefs":[{"name":"src"}],
		"channelRefs":[{"name":"chan"}],
		"toolsets":{"refs":[{"name":"ts"}]},
		"mcpConfigs":{"refs":[{"name":"mc"}]},
		"agents":[
			{"name":"a","capabilityRef":{"name":"cap"}},
			{"name":"b","coordinatorRef":{"name":"inner"}}
		]
	}`, "{}")
	inline := coretest.Obj("coordinators", "inner", "1", `{"capabilityRef":{"name":"cap2"}}`, "{}")
	capability := coretest.Obj("agentcapabilities", "cap", "1", `{"profileRef":{"name":"prof"},"runtimeRef":{"name":"rt"}}`, "{}")
	targets := []*kernel.Object{
		coretest.Obj("agentprofiles", "prof", "1", "{}", "{}"),
		coretest.Obj("signalsources", "src", "1", "{}", "{}"),
		coretest.Obj("channels", "chan", "1", "{}", "{}"),
		coretest.Obj("mcptoolsets", "ts", "1", "{}", "{}"),
		coretest.Obj("mcpconfigs", "mc", "1", "{}", "{}"),
		coretest.Obj("agentcapabilities", "cap2", "1", "{}", "{}"),
		coretest.Obj("agentruntimes", "rt", "1", "{}", "{}"),
	}
	cache := coretest.NewCache(t, append([]*kernel.Object{pipeline, coord, inline, capability}, targets...)...)

	if refs := InboundRefs(cache, "agentcapabilities", "cap"); !hasInbound(refs, "pipelines", "p", "capabilityRef") ||
		!hasInbound(refs, "coordinators", "co", "agents[a].capabilityRef") {
		t.Fatalf("agentcapabilities: %+v", refs)
	}
	if refs := InboundRefs(cache, "agentcapabilities", "cap2"); !hasInbound(refs, "coordinators", "inner", "capabilityRef") {
		t.Fatalf("agentcapabilities (inner): %+v", refs)
	}
	if refs := InboundRefs(cache, "coordinators", "inner"); !hasInbound(refs, "coordinators", "co", "agents[b].coordinatorRef") {
		t.Fatalf("coordinators: %+v", refs)
	}
	if refs := InboundRefs(cache, "agentprofiles", "prof"); !hasInbound(refs, "coordinators", "co", "profileRef") {
		t.Fatalf("agentprofiles: %+v", refs)
	}
	if refs := InboundRefs(cache, "signalsources", "src"); !hasInbound(refs, "coordinators", "co", "signalSourceRefs") {
		t.Fatalf("signalsources: %+v", refs)
	}
	if refs := InboundRefs(cache, "channels", "chan"); !hasInbound(refs, "coordinators", "co", "channelRefs") {
		t.Fatalf("channels: %+v", refs)
	}
	if refs := InboundRefs(cache, "mcptoolsets", "ts"); !hasInbound(refs, "coordinators", "co", "toolsets.refs") {
		t.Fatalf("mcptoolsets: %+v", refs)
	}
	if refs := InboundRefs(cache, "mcpconfigs", "mc"); !hasInbound(refs, "coordinators", "co", "mcpConfigs.refs") {
		t.Fatalf("mcpconfigs: %+v", refs)
	}
	if refs := InboundRefs(cache, "agentruntimes", "rt"); !hasInbound(refs, "agentcapabilities", "cap", "runtimeRef") {
		t.Fatalf("agentruntimes: %+v", refs)
	}
}

// A Coordinator referencing a capability carries no inline profile, toolsets
// or MCP configs, so those must not appear as references.
func TestInboundRefsIgnoreInlineFieldsBehindACapabilityRef(t *testing.T) {
	coord := coretest.Obj("coordinators", "co", "1", `{
		"capabilityRef":{"name":"cap"},
		"profileRef":{"name":"prof"},
		"toolsets":{"refs":[{"name":"ts"}]},
		"mcpConfigs":{"refs":[{"name":"mc"}]}
	}`, "{}")
	cache := coretest.NewCache(t, coord)
	for _, k := range []string{"agentprofiles", "mcptoolsets", "mcpconfigs"} {
		name := map[string]string{"agentprofiles": "prof", "mcptoolsets": "ts", "mcpconfigs": "mc"}[k]
		if refs := InboundRefs(cache, k, name); len(refs) != 0 {
			t.Fatalf("%s: %+v", k, refs)
		}
	}
}

// A source only a Coordinator claims is still claimed.
func TestClaimedSourcesIncludesCoordinators(t *testing.T) {
	cache := coretest.NewCache(t,
		coretest.Obj("pipelines", "p", "1", `{"profileRef":{"name":"x"},"signalSourceRefs":[{"name":"a"}]}`, "{}"),
		coretest.Obj("coordinators", "co", "1", `{"profileRef":{"name":"x"},"signalSourceRefs":[{"name":"b"}]}`, "{}"))
	got := claimedSources(cache)
	if !got["a"] || !got["b"] || got["c"] {
		t.Fatalf("claimed: %+v", got)
	}
}

// summaryLine is the one key fact per kind. The coordination kinds and the
// capability-routed pipeline shape had no direct test.
func TestSummaryLinePerKind(t *testing.T) {
	cases := []struct{ kind, spec, status, want string }{
		{"pipelines", `{"profileRef":{"name":"ops"},"signalSourceRefs":[{"name":"a"}],"channelRefs":[{"name":"c"},{"name":"d"}]}`, "", "profile ops, 1 source, 2 channels"},
		{"pipelines", `{"capabilityRef":{"name":"shared"}}`, "", "capability shared"},
		{"channels", `{"adapter":"telegram"}`, "", "adapter telegram"},
		{"channels", `{}`, "", ""},
		{"agentprofiles", `{"runtimeRef":{"name":"claude"}}`, "", "runtime claude"},
		{"agentprofiles", `{}`, "", ""},
		{"conversations", `{"causedBy":{"parent":"root-1","entry":"triage"}}`, `{"phase":"Idle"}`, "member of root-1"},
		{"conversations", `{}`, `{"phase":"Running"}`, "running"},
		{"conversations", `{}`, `{}`, ""},
		{"agentcapabilities", `{"profileRef":{"name":"ops"}}`, "", "profile ops"},
		{"agentcapabilities", `{}`, "", ""},
		{"coordinators", `{"agents":[{"name":"a"},{"name":"b"}]}`, "", "2 agents"},
		{"signals", `{}`, `{"phase":"PartiallyRouted"}`, "partiallyrouted"},
		// "unclaimed", not the real system's other drop reason "cooldown":
		// the console never names that one at all (state-store-generic-
		// contract design D-8 — the store, not this module, owns it), and
		// this fixture's job is only to prove summaryLine lowercases the
		// phase and appends any reason in parentheses, which any drop
		// reason exercises equally.
		{"signals", `{}`, `{"phase":"Dropped","reason":"unclaimed"}`, "dropped (unclaimed)"},
		{"signals", `{}`, `{}`, ""},
		{"unknown", `{}`, "", ""},
	}
	for _, c := range cases {
		o := coretest.Obj(c.kind, "x", "1", c.spec, c.status)
		if got := summaryLine(o); got != c.want {
			t.Errorf("%s %s: got %q, want %q", c.kind, c.spec, got, c.want)
		}
	}
}

// A Pipeline's icon reaches its list row as it reaches the graph and the
// vocabulary: verbatim, and only where one is declared.
func TestInventoryPublishesThePipelineIcon(t *testing.T) {
	iconed := InventoryRow(coretest.Obj("pipelines", "iconed", "1", `{"profileRef":{"name":"p"},"icon":"aops:kubernetes"}`, "{}"), 0)
	if iconed.Icon != "aops:kubernetes" {
		t.Fatalf("icon = %q, want aops:kubernetes", iconed.Icon)
	}
	plain := InventoryRow(coretest.Obj("channels", "plain", "1", `{"adapter":"console"}`, "{}"), 0)
	if plain.Icon != "" {
		t.Fatalf("icon = %q, want none on a channel", plain.Icon)
	}
}

// 3.2: a detail's "used by" references carry the REFERENCING object's own
// icon, so a chip draws it with no second request (design D-4's second
// bullet).
func TestInboundRefCarriesTheReferencingObjectsIcon(t *testing.T) {
	pipeline := coretest.Obj("pipelines", "icon-pipe", "1",
		`{"icon":"aops:pipeline-y","profileRef":{"name":"prof1"},"channelRefs":[{"name":"chan1"}]}`, "{}")
	channel := coretest.Obj("channels", "chan1", "1", `{"adapter":"ca1"}`, "{}")
	cache := coretest.NewCache(t, pipeline, channel)

	refs := InboundRefs(cache, "channels", "chan1")
	if len(refs) != 1 || refs[0].Kind != "pipelines" || refs[0].Name != "icon-pipe" {
		t.Fatalf("inbound refs: %+v", refs)
	}
	if refs[0].Icon != "aops:pipeline-y" {
		t.Fatalf("inbound ref icon: got %q, want %q", refs[0].Icon, "aops:pipeline-y")
	}
}

// 3.1: a kind whose spec carries no `icon` key at all — Conversation and
// Signal inherit theirs instead (design D-3) — decodes to "", which is
// "absent", not an error and not a kind default.
func TestIconOfIsEmptyForAKindWithNoIconField(t *testing.T) {
	o := coretest.Obj("conversations", "conv-1", "1", `{"profileRef":{"name":"p"}}`, `{"phase":"Idle"}`)
	if got := kernel.IconOf(o); got != "" {
		t.Fatalf("iconOf on a kind with no icon field: got %q, want empty", got)
	}
}

func TestObjectYAMLIsStableAndQuotesWhatWouldParseAsSomethingElse(t *testing.T) {
	o := coretest.Obj("channels", "tg", "1", `{"adapter":"telegram","config":{"chatId":"-100","enabled":"true","note":"a: b","lines":"x\ny"}}`, "{}")
	y := ObjectYAML(o)
	for _, want := range []string{"apiVersion: agentops.dev/v1alpha1", "kind: Channel", "adapter: telegram", `enabled: "true"`, `note: "a: b"`} {
		if !strings.Contains(y, want) {
			t.Errorf("YAML lacks %q:\n%s", want, y)
		}
	}
	if y != ObjectYAML(o) {
		t.Fatal("the YAML of one object must not change between renders")
	}
}

func TestObjectYAMLNamesTheGroupOfAnInstallKind(t *testing.T) {
	y := ObjectYAML(coretest.Obj("deployments", "d", "1", `{"replicas":1}`, "{}"))
	if !strings.Contains(y, "apiVersion: apps/v1") || !strings.Contains(y, "kind: Deployment") {
		t.Fatalf("a deployment is apps/v1:\n%s", y)
	}
}

func TestFindingsOfAnEmptyClusterAreNone(t *testing.T) {
	if got := Findings(coretest.NewCache(t)); len(got) != 0 {
		t.Fatalf("an empty cluster has no findings: %+v", got)
	}
}

var _ = kernel.KindPods
