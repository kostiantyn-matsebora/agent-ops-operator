package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// entity-icons, section 3 (console service): the manager-equivalent rule —
// publish the declared icon string verbatim, for every authored kind, and
// never substitute a kind default (design D-4). The kind default is
// resolved client-side, in the UI's model/, which these tests have no part
// of.

// iconFixture is one authored-kind object declaring an icon, named so a test
// can address both the object and the icon it expects back.
type iconFixture struct {
	kind, name, icon string
}

// iconSpecTemplates is the minimal valid spec JSON per authored kind, with a
// `%s` for the icon value — just enough of each kind's own required fields
// (profileRef, adapter, image...) for decodeSpec and the cache to accept it.
var iconSpecTemplates = map[string]string{
	"pipelines":         `{"icon":"%s","profileRef":{"name":"prof1"}}`,
	"coordinators":      `{"icon":"%s","profileRef":{"name":"prof1"}}`,
	"agentcapabilities": `{"icon":"%s","profileRef":{"name":"prof1"}}`,
	"agentprofiles":     `{"icon":"%s"}`,
	"agentruntimes":     `{"icon":"%s","image":"example/runtime:1"}`,
	"channels":          `{"icon":"%s","adapter":"ca1"}`,
	"channeladapters":   `{"icon":"%s","image":"example/ca:1"}`,
	"signalsources":     `{"icon":"%s","adapter":"sa1"}`,
	"signaladapters":    `{"icon":"%s","image":"example/sa:1"}`,
	"mcptoolsets":       `{"icon":"%s","tools":["Read"]}`,
	"mcpconfigs":        `{"icon":"%s","servers":{}}`,
}

// elevenAuthoredKinds builds one object per authored kind
// (specs/entity-icons/spec.md's "Eleven authored kinds declare an optional
// icon" list), each declaring its own icon distinct from the others.
func elevenAuthoredKinds() ([]iconFixture, []*Object) {
	fixtures := []iconFixture{
		{"pipelines", "p1", "aops:pipeline-x"},
		{"coordinators", "co1", "aops:coordinator-x"},
		{"agentcapabilities", "cap1", "aops:agent-capability-x"},
		{"agentprofiles", "prof1", "aops:agent-profile-x"},
		{"agentruntimes", "rt1", "aops:agent-runtime-x"},
		{"channels", "chan1", "aops:channel-x"},
		{"channeladapters", "ca1", "aops:channel-adapter-x"},
		{"signalsources", "src1", "aops:signal-source-x"},
		{"signaladapters", "sa1", "aops:signal-adapter-x"},
		{"mcptoolsets", "ts1", "aops:mcp-toolset-x"},
		{"mcpconfigs", "mc1", "aops:mcp-config-x"},
	}
	objs := make([]*Object, 0, len(fixtures))
	for _, f := range fixtures {
		spec := fmt.Sprintf(iconSpecTemplates[f.kind], f.icon)
		objs = append(objs, obj(f.kind, f.name, "1", spec, "{}"))
	}
	return fixtures, objs
}

// 3.1: iconOf is kind-blind — every one of the eleven authored kinds' own
// declared icon rides an inventory row and a detail, not only a Pipeline's.
func TestIconOfCarriesOnEveryAuthoredKindsRowAndDetail(t *testing.T) {
	fixtures, objs := elevenAuthoredKinds()
	api, _, _ := apiUnderTest(t, "tok", objs...)
	h := api.Handler(http.NotFoundHandler())

	for _, f := range fixtures {
		var rows []InventoryRow
		getJSON(t, h, "/api/config/"+f.kind, &rows)
		if len(rows) != 1 || rows[0].Icon != f.icon {
			t.Fatalf("%s inventory row icon: got %+v, want %q", f.kind, rows, f.icon)
		}

		var detail Detail
		getJSON(t, h, "/api/config/"+f.kind+"/"+f.name, &detail)
		if got := iconOf(detail.Object); got != f.icon {
			t.Fatalf("%s detail icon: got %q, want %q", f.kind, got, f.icon)
		}
	}
}

// 3.1: a kind whose spec carries no `icon` key at all — Conversation and
// Signal inherit theirs instead (design D-3) — decodes to "", which is
// "absent", not an error and not a kind default.
func TestIconOfIsEmptyForAKindWithNoIconField(t *testing.T) {
	o := obj("conversations", "conv-1", "1", `{"profileRef":{"name":"p"}}`, `{"phase":"Idle"}`)
	if got := iconOf(o); got != "" {
		t.Fatalf("iconOf on a kind with no icon field: got %q, want empty", got)
	}
}

// 3.2: the graph generalizes newNode's icon-setting past "pipelines" — every
// CRD-kind node carries its object's declared icon.
func TestTopologyNodesCarryDeclaredIconForEveryCRDKind(t *testing.T) {
	fixtures, objs := elevenAuthoredKinds()
	topo := BuildTopology(staticCache(objs...))

	for _, f := range fixtures {
		n := findNode(topo, f.kind, f.name)
		if n == nil {
			t.Fatalf("%s/%s missing from the graph", f.kind, f.name)
		}
		if n.Icon != f.icon {
			t.Fatalf("%s/%s node icon: got %q, want %q", f.kind, f.name, n.Icon, f.icon)
		}
	}
}

// 3.2: a detail's "used by" references carry the REFERENCING object's own
// icon, so a chip draws it with no second request (design D-4's second
// bullet).
func TestInboundRefCarriesTheReferencingObjectsIcon(t *testing.T) {
	pipeline := obj("pipelines", "icon-pipe", "1",
		`{"icon":"aops:pipeline-y","profileRef":{"name":"prof1"},"channelRefs":[{"name":"chan1"}]}`, "{}")
	channel := obj("channels", "chan1", "1", `{"adapter":"ca1"}`, "{}")
	api, _, _ := apiUnderTest(t, "tok", pipeline, channel)

	refs := api.inboundRefs("channels", "chan1")
	if len(refs) != 1 || refs[0].Kind != "pipelines" || refs[0].Name != "icon-pipe" {
		t.Fatalf("inbound refs: %+v", refs)
	}
	if refs[0].Icon != "aops:pipeline-y" {
		t.Fatalf("inbound ref icon: got %q, want %q", refs[0].Icon, "aops:pipeline-y")
	}
}

// 3.3: the vocabulary-shaped fetch's (kind, name) → icon map covers every
// authored object and moves the moment an object's icon changes, with no
// second fetch of the object itself (design D-4's fourth bullet).
func TestEntityIconsMapCoversEveryAuthoredObjectAndMovesLive(t *testing.T) {
	fixtures, objs := elevenAuthoredKinds()
	api, _, _, cache := apiWithOptions(t, "tok", true, objs...)

	icons := api.entityIcons()
	for _, f := range fixtures {
		key := f.kind + "/" + f.name
		if got, ok := icons[key]; !ok || got != f.icon {
			t.Fatalf("entityIcons[%s]: got %q, ok=%v, want %q", key, got, ok, f.icon)
		}
	}

	// changing a live object's icon must be reflected on the next read — the
	// map is derived from the cache on each call, never a cached answer of
	// its own.
	cache.apply("MODIFIED", obj("pipelines", "p1", "2",
		`{"icon":"aops:pipeline-changed","profileRef":{"name":"prof1"}}`, "{}"))
	if got := api.entityIcons()["pipelines/p1"]; got != "aops:pipeline-changed" {
		t.Fatalf("entityIcons did not move with a live icon change: got %q", got)
	}
}

// 3.3: the same map rides the /api/vocabulary response, which is the
// existing vocabulary-shaped fetch design D-4 names.
func TestVocabularyResponsePublishesTheEntityIconsMap(t *testing.T) {
	api, _, _ := apiUnderTest(t, "tok",
		obj("pipelines", "ready", "1", `{"icon":"aops:pipeline-x","profileRef":{"name":"p"}}`, cond("Ready", "True", "")),
		obj("signalsources", "src1", "1", `{"icon":"aops:signal-source-x","adapter":"sa1"}`, "{}"),
	)
	h := api.Handler(http.NotFoundHandler())

	var out struct {
		Entries []Entry           `json:"entries"`
		Icons   map[string]string `json:"icons"`
	}
	getJSON(t, h, "/api/vocabulary", &out)

	if got := out.Icons["pipelines/ready"]; got != "aops:pipeline-x" {
		t.Fatalf("vocabulary icons map missing/wrong pipeline entry: %+v", out.Icons)
	}
	if got := out.Icons["signalsources/src1"]; got != "aops:signal-source-x" {
		t.Fatalf("vocabulary icons map missing/wrong signalsource entry: %+v", out.Icons)
	}
}

// 3.4: the thing design D-4 is strict about. An object declaring no icon
// SHALL publish an absent icon — never the kind default
// (`aops:signal-source`) substituted server-side, which is the UI's job.
func TestAbsentIconPublishesAsAbsentNeverAKindDefault(t *testing.T) {
	src := obj("signalsources", "no-icon", "1", `{"adapter":"sa1"}`, "{}")
	api, _, _ := apiUnderTest(t, "tok", src)
	h := api.Handler(http.NotFoundHandler())

	const kindDefault = "aops:signal-source"

	// iconOf itself must answer "", not the default.
	if got := iconOf(src); got != "" {
		t.Fatalf("iconOf on a declared-nothing object: got %q, want empty", got)
	}

	// The wire format must OMIT the field (omitempty), not send it empty and
	// certainly not send the kind default — checked against the raw JSON,
	// since a zero-value Go string and an omitted JSON key both unmarshal to
	// "" and would hide a regression that started sending the key.
	rec := authed(t, h, "GET", "/api/config/signalsources", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/config/signalsources: %d %s", rec.Code, rec.Body.String())
	}
	var raw []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 1 {
		t.Fatalf("want one row, got %+v", raw)
	}
	if v, present := raw[0]["icon"]; present {
		t.Fatalf("row carries an icon key (%v) for an object declaring none — the manager-equivalent rule is silence, never a kind default", v)
	}
	if strings.Contains(rec.Body.String(), kindDefault) {
		t.Fatalf("response substitutes the kind default: %s", rec.Body.String())
	}

	// Same rule on the detail.
	rec = authed(t, h, "GET", "/api/config/signalsources/no-icon", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/config/signalsources/no-icon: %d %s", rec.Code, rec.Body.String())
	}
	var detailRaw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &detailRaw); err != nil {
		t.Fatal(err)
	}
	objectRaw, _ := detailRaw["object"].(map[string]any)
	specRaw, _ := objectRaw["spec"].(map[string]any)
	if v, present := specRaw["icon"]; present {
		t.Fatalf("detail's object.spec carries an icon key (%v) though none was declared", v)
	}

	// And the (kind, name) → icon map: present, but empty — a MISSING entry
	// would read as "unknown object" on a surface holding only a name, which
	// is a different fact than "this object declared nothing".
	icons := api.entityIcons()
	if got, ok := icons["signalsources/no-icon"]; !ok || got != "" {
		t.Fatalf("entityIcons[signalsources/no-icon]: got %q, ok=%v, want \"\", ok=true", got, ok)
	}
}
