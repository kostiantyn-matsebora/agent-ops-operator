package config_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/config/domain"
)

// composed builds the config module ALONE over objs and returns the core's
// handler, as a browser reaches it.
func composed(t *testing.T, objs ...*kernel.Object) http.Handler {
	t.Helper()
	svc := coretest.Services(t, coretest.Config(), objs...)
	if _, err := config.Compose(svc); err != nil {
		t.Fatalf("compose: %v", err)
	}
	return svc.Handler()
}

// 4.3: cross-object findings, and the source distinction. A condition a
// reconciler wrote and a cross-reference the console derived carry different
// authority.
func TestFindingsAreDerivedAndMarked(t *testing.T) {
	h := composed(t, coretest.Install()...)

	var findings []contract.Finding
	coretest.GetJSON(t, h, "/api/config/findings", &findings)

	byCheck := map[string][]contract.Finding{}
	for _, f := range findings {
		byCheck[f.Check] = append(byCheck[f.Check], f)
	}
	// the broken pipeline names a profile and a channel that do not exist
	if len(byCheck[domain.CheckDanglingRef]) != 2 {
		t.Fatalf("want 2 dangling refs, got %+v", byCheck[domain.CheckDanglingRef])
	}
	// the slack channel names an adapter nothing serves
	if len(byCheck[domain.CheckUnservedChannel]) != 1 || byCheck[domain.CheckUnservedChannel][0].Name != "slack" {
		t.Fatalf("unserved channel: %+v", byCheck[domain.CheckUnservedChannel])
	}
	// The unclaimed source already REPORTS Wired=False, so the console does not
	// derive a duplicate — the reported condition is authoritative.
	if len(byCheck[domain.CheckUnclaimedSource]) != 0 {
		t.Fatalf("a reported condition must not be duplicated as a finding: %+v", byCheck[domain.CheckUnclaimedSource])
	}
}

// 4.3: detail carries conditions, YAML, inbound references and per-object
// findings.
func TestDetailCarriesReferencesAndYAML(t *testing.T) {
	h := composed(t, coretest.Install()...)

	var detail contract.Detail
	coretest.GetJSON(t, h, "/api/config/channels/console", &detail)
	if detail.Health != kernel.HealthOK {
		t.Fatalf("health: %v", detail.Health)
	}
	if len(detail.UsedBy) != 1 || detail.UsedBy[0].Name != "k8s-ops" || detail.UsedBy[0].Field != "channelRefs" {
		t.Fatalf("inbound references wrong: %+v", detail.UsedBy)
	}
	if !strings.Contains(detail.YAML, "adapter: console") {
		t.Fatalf("YAML missing spec:\n%s", detail.YAML)
	}

	// a toolset knows which pipelines bind it — the "is it safe to delete this"
	// answer
	var ts contract.Detail
	coretest.GetJSON(t, h, "/api/config/mcptoolsets/observe", &ts)
	if len(ts.UsedBy) != 1 || ts.UsedBy[0].Field != "toolsets.refs" {
		t.Fatalf("toolset references wrong: %+v", ts.UsedBy)
	}
}

// handleKinds (GET /api/config) was wired but never requested — every other
// config test goes straight for a per-kind listing.
func TestHandleKindsEndpoint(t *testing.T) {
	h := composed(t, coretest.Install()...)

	var out []contract.KindInfo
	coretest.GetJSON(t, h, "/api/config/kinds", &out)
	if len(out) != len(core.ConfigurableKinds) {
		t.Fatalf("want one row per agentops.dev kind, got %d", len(out))
	}
	byKind := map[string]contract.KindInfo{}
	for _, k := range out {
		byKind[k.Kind] = k
	}
	if byKind["pipelines"].Count != 2 || byKind["pipelines"].Title != "Pipeline" {
		t.Fatalf("pipelines row wrong: %+v", byKind["pipelines"])
	}
	if !byKind["pipelines"].Synced {
		t.Fatal("a fully-loaded fixture cache must report every kind synced")
	}
}

func TestUnknownKindIsRefused(t *testing.T) {
	h := composed(t)
	// secrets are not in Kinds — the console has no path to any resource
	// outside the agentops group, and asking for one is a 404 here
	if rec := coretest.Do(h, "GET", "/api/config/secrets", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("want 404 for an unwatched kind, got %d", rec.Code)
	}
}

func TestInventoryCarriesConditionsVerbatim(t *testing.T) {
	ch := coretest.Obj("channels", "tg", "1", `{"adapter":"telegram"}`,
		`{"conditions":[{"type":"Served","status":"False","reason":"NoAdapter","message":"no ChannelAdapter named telegram"}]}`)
	h := composed(t, ch)

	rec := coretest.Do(h, "GET", "/api/config/channels", "")
	var rows []contract.InventoryRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Health != kernel.HealthBad || len(rows[0].Conditions) != 1 {
		t.Fatalf("inventory row wrong: %+v", rows)
	}
	if rows[0].Conditions[0].Message == "" || rows[0].Summary != "adapter telegram" {
		t.Fatalf("condition/summary not surfaced: %+v", rows[0])
	}
}

// inboundRefs is the detail view's "what points at this" panel. Every kind it
// knows how to answer for gets one pipeline (or one profile/adapter) that
// names it, so a regression narrowing the switch to fewer kinds shows up as a
// missing row rather than as silently-empty everywhere.
func TestInboundRefsFindsEveryKindOfPointer(t *testing.T) {
	pipeline := coretest.Obj("pipelines", "p", "1", `{
		"profileRef":{"name":"prof"},
		"signalSourceRefs":[{"name":"src"}],
		"channelRefs":[{"name":"chan"}],
		"toolsets":{"refs":[{"name":"ts"}]},
		"mcpConfigs":{"refs":[{"name":"mc"}]}
	}`, "{}")
	profile := coretest.Obj("agentprofiles", "prof", "1", `{"runtimeRef":{"name":"rt"}}`, "{}")
	channel := coretest.Obj("channels", "chan", "1", `{"adapter":"impl"}`, "{}")
	signalAdapter := coretest.Obj("signaladapters", "sa", "1", `{"servedBy":{"name":"impl"}}`, "{}")
	// Every name the pipeline (or a served object) points at must also exist
	// as its own object, or handleDetail 404s before inboundRefs ever runs.
	targets := []*kernel.Object{
		coretest.Obj("signalsources", "src", "1", "{}", "{}"),
		coretest.Obj("mcptoolsets", "ts", "1", "{}", "{}"),
		coretest.Obj("mcpconfigs", "mc", "1", "{}", "{}"),
		coretest.Obj("channeladapters", "impl", "1", "{}", "{}"),
		coretest.Obj("agentruntimes", "rt", "1", "{}", "{}"),
	}
	h := composed(t, append([]*kernel.Object{pipeline, profile, channel, signalAdapter}, targets...)...)

	usedBy := func(kind, name string) []contract.InboundRef {
		t.Helper()
		rec := coretest.Do(h, "GET", "/api/config/"+kind+"/"+name, "")
		var d contract.Detail
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatalf("%s/%s: %v (%s)", kind, name, err, rec.Body.String())
		}
		return d.UsedBy
	}
	has := func(refs []contract.InboundRef, kind, name, field string) bool {
		for _, r := range refs {
			if r.Kind == kind && r.Name == name && r.Field == field {
				return true
			}
		}
		return false
	}

	if refs := usedBy("agentprofiles", "prof"); !has(refs, "pipelines", "p", "profileRef") {
		t.Fatalf("agentprofiles: %+v", refs)
	}
	if refs := usedBy("signalsources", "src"); !has(refs, "pipelines", "p", "signalSourceRefs") {
		t.Fatalf("signalsources: %+v", refs)
	}
	if refs := usedBy("channels", "chan"); !has(refs, "pipelines", "p", "channelRefs") {
		t.Fatalf("channels: %+v", refs)
	}
	if refs := usedBy("mcptoolsets", "ts"); !has(refs, "pipelines", "p", "toolsets.refs") {
		t.Fatalf("mcptoolsets: %+v", refs)
	}
	if refs := usedBy("mcpconfigs", "mc"); !has(refs, "pipelines", "p", "mcpConfigs.refs") {
		t.Fatalf("mcpconfigs: %+v", refs)
	}
	if refs := usedBy("channeladapters", "impl"); !has(refs, "channels", "chan", "adapter") ||
		!has(refs, "signaladapters", "sa", "servedBy") {
		t.Fatalf("channeladapters: %+v", refs)
	}
	if refs := usedBy("agentruntimes", "rt"); !has(refs, "agentprofiles", "prof", "runtimeRef") {
		t.Fatalf("agentruntimes: %+v", refs)
	}
}

// kindColumns projects one CR into the list view's per-kind columns. Every
// switch case is its own display contract, so each gets an object whose spec
// actually exercises the fields that case reads.
func TestInventoryColumnsCoverEveryKind(t *testing.T) {
	pipeline := coretest.Obj("pipelines", "p", "1", `{
		"profileRef":{"name":"prof"},
		"signalSourceRefs":[{"name":"src"}],
		"channelRefs":[{"name":"chan"}],
		"toolsets":{"mode":"merge","refs":[{"name":"ts"}]},
		"mcpConfigs":{"refs":[{"name":"mc"}]}
	}`, "{}")
	profile := coretest.Obj("agentprofiles", "prof", "1", `{"runtimeRef":{"name":"rt"},"repository":{"url":"https://example.com/org/repo.git","ref":"main"}}`, "{}")
	channelAdapter := coretest.Obj("channeladapters", "impl", "1", `{"image":"agentops-adapter-impl:1.0","servedBy":{"kind":"ChannelAdapter","name":"impl"}}`, "{}")
	runtime := coretest.Obj("agentruntimes", "rt", "1", `{"image":"agentops-runtime-claude:1.0"}`, "{}")
	toolset := coretest.Obj("mcptoolsets", "ts", "1", `{"tools":["Read","Bash(git:*)"]}`, "{}")
	mcpConfig := coretest.Obj("mcpconfigs", "mc", "1", `{"servers":{"z-server":{},"a-server":{}}}`, "{}")
	convo := coretest.Obj("conversations", "c", "1", `{"profileRef":{"name":"prof"}}`, `{"phase":"Working"}`)
	h := composed(t, pipeline, profile, channelAdapter, runtime, toolset, mcpConfig, convo)

	columns := func(kind string) map[string]string {
		t.Helper()
		rec := coretest.Do(h, "GET", "/api/config/"+kind, "")
		var rows []contract.InventoryRow
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
			t.Fatalf("%s: %v (%s)", kind, err, rec.Body.String())
		}
		return rows[0].Columns
	}

	if c := columns("pipelines"); c["toolsMode"] != "merge" || c["toolsets"] != "ts" || c["mcpConfigs"] != "mc" || c["sources"] != "src" || c["channels"] != "chan" {
		t.Fatalf("pipelines columns: %+v", c)
	}
	if c := columns("agentprofiles"); c["runtime"] != "rt" || c["repository"] != "https://example.com/org/repo.git" {
		t.Fatalf("agentprofiles columns: %+v", c)
	}
	if c := columns("channeladapters"); c["image"] == "" || c["servedBy"] != "ChannelAdapter/impl" {
		t.Fatalf("channeladapters columns: %+v", c)
	}
	if c := columns("agentruntimes"); c["image"] == "" {
		t.Fatalf("agentruntimes columns: %+v", c)
	}
	if c := columns("mcptoolsets"); c["tools"] != "Read, Bash(git:*)" {
		t.Fatalf("mcptoolsets columns: %+v", c)
	}
	if c := columns("mcpconfigs"); c["servers"] != "a-server, z-server" {
		t.Fatalf("mcpconfigs columns: %+v", c)
	}
	if c := columns("conversations"); c["phase"] != "Working" || c["profile"] != "prof" {
		t.Fatalf("conversations columns: %+v", c)
	}
}

// The Signal kind's columns, apart from the other kinds' so neither test
// function outgrows the complexity bound.
func TestInventoryColumnsCoverSignals(t *testing.T) {
	signal := coretest.Obj("signals", "sig1", "1",
		`{"sourceRef":{"name":"cluster-events"},"adapter":"k8s-events","initiationId":"abc-123","signalId":"m-1"}`,
		`{"phase":"PartiallyRouted"}`)
	h := composed(t, signal)
	rec := coretest.Do(h, "GET", "/api/config/signals", "")
	var rows []contract.InventoryRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("signals: %v (%s)", err, rec.Body.String())
	}
	if c := rows[0].Columns; c["source"] != "cluster-events" || c["initiationId"] != "abc-123" ||
		c["phase"] != "PartiallyRouted" || c["reason"] != "" {
		t.Fatalf("signals columns: %+v", c)
	}
}

func TestDetailReturnsOpaqueConfigUntouched(t *testing.T) {
	ch := coretest.Obj("channels", "tg", "1", `{"adapter":"telegram","config":{"chatId":"-100","approvers":[7]}}`, "{}")
	h := composed(t, ch)

	rec := coretest.Do(h, "GET", "/api/config/channels/tg", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: %d", rec.Code)
	}
	var out contract.Detail
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out.Object.Spec), `"chatId":"-100"`) {
		t.Fatalf("opaque config must pass through verbatim: %s", out.Object.Spec)
	}
	// and the YAML view carries it too, so what an operator copies matches what
	// the cluster holds
	if !strings.Contains(out.YAML, "chatId") || !strings.Contains(out.YAML, "kind: Channel") {
		t.Fatalf("YAML view wrong:\n%s", out.YAML)
	}
}

func TestInventoryColumnsCoverCoordinationKinds(t *testing.T) {
	byCap := coretest.Obj("pipelines", "p1", "1", `{"capabilityRef":{"name":"cap"},"signalSourceRefs":[{"name":"src"}]}`, "{}")
	capability := coretest.Obj("agentcapabilities", "cap", "1", `{
		"profileRef":{"name":"prof"},"runtimeRef":{"name":"rt"},
		"toolsets":{"refs":[{"name":"ts"}]},"mcpConfigs":{"refs":[{"name":"mc"}]}
	}`, "{}")
	coordCap := coretest.Obj("coordinators", "co1", "1", `{"capabilityRef":{"name":"cap"},"signalSourceRefs":[{"name":"src"}],"channelRefs":[{"name":"chan"}],"agents":[{"name":"a"},{"name":"b"}]}`, "{}")
	coordInline := coretest.Obj("coordinators", "co2", "1", `{"profileRef":{"name":"prof"}}`, "{}")
	convo := coretest.Obj("conversations", "c", "1", `{"profileRef":{"name":"prof"},"coordinatorRef":{"name":"co1"},"causedBy":{"parent":"root","entry":"a"}}`, `{"phase":"Working"}`)
	h := composed(t, byCap, capability, coordCap, coordInline, convo)

	columns := func(kind string) []map[string]string {
		t.Helper()
		rec := coretest.Do(h, "GET", "/api/config/"+kind, "")
		var rows []contract.InventoryRow
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		var out []map[string]string //nolint:prealloc // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		for _, r := range rows {
			out = append(out, r.Columns)
		}
		return out
	}

	if c := columns("pipelines")[0]; c["capability"] != "cap" || c["profile"] != "" {
		t.Fatalf("pipelines: %+v", c)
	}
	if c := columns("agentcapabilities")[0]; c["profile"] != "prof" || c["runtime"] != "rt" || c["toolsets"] != "ts" || c["mcpConfigs"] != "mc" {
		t.Fatalf("agentcapabilities: %+v", c)
	}
	coords := columns("coordinators")
	if len(coords) != 2 {
		t.Fatalf("coordinators: %+v", coords)
	}
	if c := coords[0]; c["capability"] != "cap" || c["sources"] != "src" || c["escalatesTo"] != "chan" || c["agents"] != "a, b" {
		t.Fatalf("coordinators[0]: %+v", c)
	}
	if c := coords[1]; c["profile"] != "prof" || c["capability"] != "" {
		t.Fatalf("coordinators[1]: %+v", c)
	}
	if c := columns("conversations")[0]; c["coordinator"] != "co1" || c["causedBy"] != "root" {
		t.Fatalf("conversations: %+v", c)
	}
}

// 3.1: iconOf is kind-blind — every one of the eleven authored kinds' own
// declared icon rides an inventory row and a detail, not only a Pipeline's.
func TestIconOfCarriesOnEveryAuthoredKindsRowAndDetail(t *testing.T) {
	fixtures, objs := coretest.ElevenAuthoredKinds()
	h := composed(t, objs...)

	for _, f := range fixtures {
		var rows []contract.InventoryRow
		coretest.GetJSON(t, h, "/api/config/"+f.Kind, &rows)
		if len(rows) != 1 || rows[0].Icon != f.Icon {
			t.Fatalf("%s inventory row icon: got %+v, want %q", f.Kind, rows, f.Icon)
		}

		var detail contract.Detail
		coretest.GetJSON(t, h, "/api/config/"+f.Kind+"/"+f.Name, &detail)
		if got := kernel.IconOf(detail.Object); got != f.Icon {
			t.Fatalf("%s detail icon: got %q, want %q", f.Kind, got, f.Icon)
		}
	}
}

func TestConfigRoutesRequireAuthentication(t *testing.T) {
	h := composed(t, coretest.Install()...)
	for _, path := range []string{"/api/config/kinds", "/api/config/findings", "/api/config/pipelines", "/api/config/pipelines/x"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, http.NoBody)) //nolint:noctx // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: want 401, got %d", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "pipeline") {
			t.Fatalf("%s leaked data in the 401 body: %s", path, rec.Body.String())
		}
	}
}

// The module composes alone, is listed under its id, hands back the findings
// contract and is refused when composed twice.
func TestConfigComposesAloneAndOffersTheFindingsContract(t *testing.T) {
	svc := coretest.Services(t, coretest.Config(), coretest.Install()...)
	findings, err := config.Compose(svc)
	if err != nil {
		t.Fatal(err)
	}
	if mods := svc.Registry.List().Modules; len(mods) != 1 || mods[0].ID != "config" {
		t.Fatalf("modules = %+v", mods)
	}
	got := findings.Findings()
	checks := map[string]int{}
	for _, f := range got {
		checks[f.Check]++
	}
	if checks[domain.CheckDanglingRef] != 2 || checks[domain.CheckUnservedChannel] != 1 {
		t.Fatalf("the contract must carry the same findings the route serves: %+v", got)
	}
	if _, err := config.Compose(svc); err == nil {
		t.Fatal("composing twice must be refused")
	}
}

func TestFindingsAreAnEmptyListNotNull(t *testing.T) {
	rec := coretest.GetJSON(t, composed(t), "/api/config/findings", nil)
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("no findings must encode as [], got %q", rec.Body.String())
	}
}

func TestUnknownObjectIsNotFound(t *testing.T) {
	h := composed(t, coretest.Install()...)
	if rec := coretest.Do(h, http.MethodGet, "/api/config/pipelines/ghost", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("an object the cache lacks = %d", rec.Code)
	}
}

// A Pipeline's detail carries the manager's resolved capabilities verbatim, or
// the reason it could not read them.
func TestPipelineDetailCarriesTheManagersResolutionOrItsError(t *testing.T) {
	h := composed(t, coretest.Install()...) // the manager at an address nothing serves
	var d contract.Detail
	coretest.GetJSON(t, h, "/api/config/pipelines/k8s-ops", &d)
	if d.Resolved != nil || d.ResolvedError == "" {
		t.Fatalf("an unreachable manager must be reported on the detail: %+v", d)
	}
}

// A delta carries the changed object in the shapes the snapshots serve.
func TestDeltaCarriesTheChangedObject(t *testing.T) {
	svc, src := coretest.LiveServices(t, coretest.Config(), coretest.Install()...)
	if _, err := config.Compose(svc); err != nil {
		t.Fatal(err)
	}
	sse := coretest.OpenStream(t, svc.Handler())

	src.Emit(t, "ADDED", coretest.Obj("channels", "fresh", "2", `{"adapter":"console"}`, coretest.Cond("Served", "True", "")))
	src.Emit(t, "ADDED", coretest.Obj("pipelines", "extra", "2", `{"profileRef":{"name":"k8s-engineer"}}`, coretest.Cond("Ready", "True", "")))
	src.Emit(t, "DELETED", coretest.Obj("channels", "slack", "4", `{"adapter":"slack"}`, "{}"))
	sse.WaitFor(t, "three deltas", func(b string) bool { return len(coretest.Events(t, b, "delta")) >= 3 })

	byName := map[string]map[string]any{}
	for _, d := range coretest.Events(t, sse.Body(), "delta") {
		byName[d["kind"].(string)+"/"+d["name"].(string)] = d
	}
	created := byName["channels/fresh"]
	if created["type"] != "ADDED" {
		t.Fatalf("a create must say so: %v", created["type"])
	}
	if row, ok := created["row"].(map[string]any); !ok || row["name"] != "fresh" || row["health"] == nil {
		t.Fatalf("a created object must arrive as the row a listing shows: %v", created["row"])
	}
	if detail, ok := created["detail"].(map[string]any); !ok || detail["object"] == nil || detail["yaml"] == "" {
		t.Fatalf("a created object must arrive as the detail a kind page shows: %v", created["detail"])
	}
	// Pipeline detail is the stated exception: it carries the manager's resolved
	// capabilities, which the console must not recompute.
	pipeline := byName["pipelines/extra"]
	if pipeline["row"] == nil || pipeline["detail"] != nil {
		t.Fatalf("a pipeline delta carries its row and no detail: %v", pipeline)
	}
	deleted := byName["channels/slack"]
	if deleted["type"] != "DELETED" || deleted["name"] != "slack" || deleted["kind"] != "channels" ||
		deleted["row"] != nil || deleted["detail"] != nil {
		t.Fatalf("a delete carries its identity and type alone: %v", deleted)
	}
}

// An applied view must be a shape a re-fetch would also produce: the stream and
// the snapshot endpoints run the SAME projection over the same object.
func TestDeltaShapesEqualTheSnapshots(t *testing.T) {
	svc, src := coretest.LiveServices(t, coretest.Config(), coretest.Install()...)
	if _, err := config.Compose(svc); err != nil {
		t.Fatal(err)
	}
	h := svc.Handler()
	sse := coretest.OpenStream(t, h)
	src.Emit(t, "MODIFIED", svc.Cache.Get("channels", "console"))
	sse.WaitFor(t, "the delta", func(b string) bool { return len(coretest.Events(t, b, "delta")) >= 1 })
	ev := coretest.Events(t, sse.Body(), "delta")[0]

	var rows []contract.InventoryRow
	coretest.GetJSON(t, h, "/api/config/channels", &rows)
	var fetchedRow contract.InventoryRow
	for _, r := range rows {
		if r.Name == "console" {
			fetchedRow = r
		}
	}
	if !jsonEqual(t, ev["row"], fetchedRow) {
		t.Fatalf("the streamed row is not the row the listing serves:\n stream: %s\n fetch:  %s", mustJSON(t, ev["row"]), mustJSON(t, fetchedRow))
	}
	var fetchedDetail contract.Detail
	coretest.GetJSON(t, h, "/api/config/channels/console", &fetchedDetail)
	if !jsonEqual(t, ev["detail"], fetchedDetail) {
		t.Fatalf("the streamed detail is not the detail the kind page serves:\n stream: %s\n fetch:  %s", mustJSON(t, ev["detail"]), mustJSON(t, fetchedDetail))
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

// jsonEqual compares two values as the browser sees them — over the wire.
func jsonEqual(t *testing.T, a, b any) bool {
	t.Helper()
	var av, bv any
	if err := json.Unmarshal([]byte(mustJSON(t, a)), &av); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if err := json.Unmarshal([]byte(mustJSON(t, b)), &bv); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return reflect.DeepEqual(av, bv)
}
