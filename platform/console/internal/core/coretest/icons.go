package coretest

import (
	"fmt"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
)

// IconFixture is one authored-kind object declaring an icon, named so a test
// can address both the object and the icon it expects back.
type IconFixture struct {
	Kind, Name, Icon string
}

// iconSpecTemplates is the minimal valid spec JSON per authored kind, with a
// `%s` for the icon value — just enough of each kind's own required fields
// (profileRef, adapter, image...) for decodeSpec and the cache to accept it.
var iconSpecTemplates = map[string]string{ //nolint:gochecknoglobals // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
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

// ElevenAuthoredKinds builds one object per authored kind
// (specs/entity-icons/spec.md's "Eleven authored kinds declare an optional
// icon" list), each declaring its own icon distinct from the others.
func ElevenAuthoredKinds() ([]IconFixture, []*kernel.Object) {
	fixtures := []IconFixture{
		{Kind: "pipelines", Name: "p1", Icon: "aops:pipeline-x"},
		{Kind: "coordinators", Name: "co1", Icon: "aops:coordinator-x"},
		{Kind: "agentcapabilities", Name: "cap1", Icon: "aops:agent-capability-x"},
		{Kind: "agentprofiles", Name: "prof1", Icon: "aops:agent-profile-x"},
		{Kind: "agentruntimes", Name: "rt1", Icon: "aops:agent-runtime-x"},
		{Kind: "channels", Name: "chan1", Icon: "aops:channel-x"},
		{Kind: "channeladapters", Name: "ca1", Icon: "aops:channel-adapter-x"},
		{Kind: "signalsources", Name: "src1", Icon: "aops:signal-source-x"},
		{Kind: "signaladapters", Name: "sa1", Icon: "aops:signal-adapter-x"},
		{Kind: "mcptoolsets", Name: "ts1", Icon: "aops:mcp-toolset-x"},
		{Kind: "mcpconfigs", Name: "mc1", Icon: "aops:mcp-config-x"},
	}
	objs := make([]*kernel.Object, 0, len(fixtures))
	for _, f := range fixtures {
		spec := fmt.Sprintf(iconSpecTemplates[f.Kind], f.Icon)
		objs = append(objs, Obj(f.Kind, f.Name, "1", spec, "{}"))
	}
	return fixtures, objs
}
