package domain

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/contract"
)

func labelled(o *kernel.Object, labels map[string]string) *kernel.Object {
	o.Metadata.Labels = labels
	return o
}

func findComponent(topo contract.Topology, id string) *contract.Component {
	for i := range topo.Components {
		if topo.Components[i].ID == id {
			return &topo.Components[i]
		}
	}
	return nil
}

func findPod(topo contract.Topology, name string) *contract.Pod {
	for i := range topo.Pods {
		if topo.Pods[i].Name == name {
			return &topo.Pods[i]
		}
	}
	return nil
}

func hasComponentEdge(topo contract.Topology, from, to, kind string) bool {
	for _, e := range topo.ComponentEdges {
		if e.From == from && e.To == to && e.Kind == kind {
			return true
		}
	}
	return false
}

func runtimePod(name, conv, image, node string) *kernel.Object {
	return labelled(coretest.Obj("pods", name, "1",
		`{"nodeName":"`+node+`","containers":[{"name":"context-sync","image":"example/context-sync:1"},`+
			`{"name":"worker","image":"`+image+`"},{"name":"egress-proxy","image":"example/egress-proxy:1"}]}`,
		`{"phase":"Running","containerStatuses":[{"name":"worker","ready":true,"restartCount":2}]}`),
		map[string]string{"app.kubernetes.io/name": "agentops-runtime", "agentops.dev/conversation": conv})
}

func TestBundleIsReadFromTheHelmLabel(t *testing.T) {
	topo := BuildTopology(coretest.NewCache(t,
		labelled(coretest.Obj("signalsources", "cluster-events", "1", `{"adapter":"k8s-events"}`, ""),
			map[string]string{"helm.sh/chart": "kubernetes-0.3.2"}),
		labelled(coretest.Obj("mcpconfigs", "ha-api", "1", `{}`, ""),
			map[string]string{"helm.sh/chart": "home-assistant-1.0.0-rc.1"}),
		coretest.Obj("agentruntimes", "default", "1", `{"image":"x:1"}`, ""),
	), nil)
	if n := findNode(topo, "signalsources", "cluster-events"); n == nil || n.Bundle != "kubernetes" {
		t.Fatalf("the bundle is the chart name without its version: %+v", n)
	}
	if n := findNode(topo, "mcpconfigs", "ha-api"); n == nil || n.Bundle != "home-assistant" {
		t.Fatalf("a hyphenated chart and a prerelease version: %+v", n)
	}
	if n := findNode(topo, "agentruntimes", "default"); n.Bundle != "" {
		t.Fatalf("shared substrate carries no bundle: %+v", n)
	}
}

func TestPodClusterNodeIsReadFromItsSpec(t *testing.T) {
	topo := BuildTopology(coretest.NewCache(t,
		runtimePod("agentops-conv-a", "a", "example/agentops-runtime-claude:1", "node-7"),
		coretest.Obj("pods", "pending-pod", "1", `{"containers":[{"name":"c","image":"i"}]}`, `{"phase":"Pending"}`),
	), nil)
	pod := findPod(topo, "agentops-conv-a")
	if pod == nil || pod.ClusterNode != "node-7" || pod.Phase != "Running" || pod.Health != kernel.HealthOK {
		t.Fatalf("a pod's node, phase and health: %+v", pod)
	}
	if pod.Conversation != "a" || len(pod.Containers) != 3 || pod.Containers[1].Role != contract.RoleRuntimeImage ||
		pod.Containers[1].Restarts != 2 || pod.Containers[0].Role != contract.RoleContextSync {
		t.Fatalf("a runtime pod opens into its containers: %+v", pod)
	}
	if p := findPod(topo, "pending-pod"); p == nil || p.ClusterNode != "" {
		t.Fatalf("an unscheduled pod has no node, not a guessed one: %+v", p)
	}
}

func TestDeclaredExternalsBecomeComponentsJoinedToTheirAdapter(t *testing.T) {
	topo := BuildTopology(coretest.NewCache(t,
		coretest.Obj("signaladapters", "alertmanager", "1",
			`{"image":"x:1","externals":[{"name":"Alertmanager","kind":"sender"},{"name":"Kubernetes API","kind":"kubernetes"}]}`,
			coretest.Cond("Ready", "True", "")),
		coretest.Obj("signaladapters", "k8s-events", "1",
			`{"image":"x:1","externals":[{"name":"Kubernetes API","kind":"kubernetes"}]}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("signaladapters", "cron", "1", `{"image":"x:1"}`, coretest.Cond("Ready", "True", "")),
	), nil)
	if n := findNode(topo, "signaladapters", "alertmanager"); n == nil || len(n.Externals) != 2 || n.Externals[0].Name != "Alertmanager" {
		t.Fatalf("the adapter node carries its declaration verbatim: %+v", n)
	}
	ext := findComponent(topo, "external/Kubernetes API")
	if ext == nil || ext.ExternalKind != "kubernetes" {
		t.Fatalf("one external per declared name, however many declare it: %+v", ext)
	}
	if !hasComponentEdge(topo, "external/Alertmanager", "signal-adapter/alertmanager", "sends") {
		t.Fatalf("a sender pushes to the adapter: %+v", topo.ComponentEdges)
	}
	if !hasComponentEdge(topo, "signal-adapter/k8s-events", "external/Kubernetes API", "calls") ||
		!hasComponentEdge(topo, "signal-adapter/alertmanager", "external/Kubernetes API", "calls") {
		t.Fatalf("the adapter calls what it faces: %+v", topo.ComponentEdges)
	}
	for _, e := range topo.ComponentEdges {
		if e.From == "signal-adapter/cron" || e.To == "signal-adapter/cron" {
			t.Fatalf("an adapter declaring nothing faces nothing: %+v", e)
		}
	}
	if n := findNode(topo, "signaladapters", "cron"); len(n.Externals) != 0 {
		t.Fatalf("no declaration, no externals: %+v", n)
	}
}

func TestRuntimeImageInSeveralPodsIsOneComponentWithACount(t *testing.T) {
	image := "ghcr.io/example/agentops-runtime-claude:0.9.0"
	topo := BuildTopology(coretest.NewCache(t,
		coretest.Obj("agentruntimes", "claude", "1", `{"image":"`+image+`"}`, ""),
		coretest.Obj("agentruntimes", "default", "1", `{"image":"`+image+`"}`, ""),
		runtimePod("agentops-conv-a", "a", image, "node-1"),
		runtimePod("agentops-conv-b", "b", image, "node-2"),
		runtimePod("agentops-conv-c", "c", image, "node-2"),
	), nil)
	var images []contract.Component
	for _, c := range topo.Components {
		if c.Role == contract.RoleRuntimeImage {
			images = append(images, c)
		}
	}
	if len(images) != 1 {
		t.Fatalf("one image is one component: %+v", images)
	}
	img := images[0]
	if img.ID != "runtime-image/"+image || img.Count != 3 || len(img.Implements) != 2 {
		t.Fatalf("three pods, two runtimes, one node: %+v", img)
	}
	if img.Harness != "Claude Code" || img.Vendor != "Anthropic" {
		t.Fatalf("an image this repository builds names its harness and vendor: %+v", img)
	}
	if cs := findComponent(topo, "context-sync/context-sync"); cs == nil || cs.Count != 3 {
		t.Fatalf("each pod's sidecar is counted on its component: %+v", cs)
	}
	if p := findPod(topo, "agentops-conv-b"); p.Component != img.ID {
		t.Fatalf("a runtime pod runs its worker's image: %+v", p)
	}
}

func TestRuntimeNodesCarryImageAndVendorFacts(t *testing.T) {
	topo := BuildTopology(coretest.NewCache(t,
		coretest.Obj("agentruntimes", "ollama", "1", `{"image":"ghcr.io/example/agentops-runtime-ollama@sha256:abc"}`, ""),
		coretest.Obj("agentruntimes", "custom", "1", `{"image":"registry.example.org/team/my-runtime:2"}`, ""),
	), nil)
	if n := findNode(topo, "agentruntimes", "ollama"); n.Vendor != "Ollama" || n.Image == "" {
		t.Fatalf("a digest-pinned image is still recognised: %+v", n)
	}
	if n := findNode(topo, "agentruntimes", "custom"); n.Vendor != "" || n.Harness != "" || n.Image != "registry.example.org/team/my-runtime:2" {
		t.Fatalf("a derived image is shown, never guessed at: %+v", n)
	}
}

func TestComponentsAreDerivedFromTheDeployments(t *testing.T) {
	topo := BuildTopology(coretest.NewCache(t,
		coretest.Obj("deployments", "agentops-manager", "1",
			`{"template":{"spec":{"containers":[{"name":"manager","image":"example/manager:1",`+
				`"env":[{"name":"CONTEXT_SYNC_IMAGE","value":"example/context-sync:1"},{"name":"EGRESS_PROXY_IMAGE","value":"example/egress-proxy:1"}]}]}}}`, ""),
		coretest.Obj("pods", "agentops-manager-5d9-abc", "1", `{"nodeName":"node-1","containers":[{"name":"manager","image":"example/manager:1"}]}`, `{"phase":"Running"}`),
		coretest.Obj("channeladapters", "telegram", "1", `{"image":"example/channel-telegram:1"}`, coretest.Cond("Ready", "False", "ImagePull")),
		coretest.Obj("deployments", "agentops-adapter-telegram", "1", `{"template":{"spec":{"containers":[{"name":"a","image":"example/channel-telegram:1"}]}}}`, ""),
		coretest.Obj("channeladapters", "console", "1", `{"image":"example/console:1"}`, coretest.Cond("Ready", "True", "")),
		coretest.Obj("signaladapters", "console", "1", `{"servedBy":{"kind":"ChannelAdapter","name":"console"}}`, ""),
		coretest.Obj("deployments", "agentops-gateway-telegram", "1", `{"template":{"spec":{"containers":[{"name":"g","image":"example/gateway-telegram:1"}]}}}`, ""),
		coretest.Obj("mcpconfigs", "k8s-api", "1", `{"servers":{"kubernetes":{"type":"http","url":"http://agentops-mcp-k8s.agent-ops.svc:8080/mcp"}}}`, ""),
		coretest.Obj("deployments", "agentops-mcp-k8s", "1", `{"template":{"spec":{"containers":[{"name":"m","image":"example/mcp:1"}]}}}`, ""),
		coretest.Obj("deployments", "agentops-mcp-k8s-admin", "1", `{"template":{"spec":{"containers":[{"name":"m","image":"example/mcp:1"}]}}}`, ""),
		coretest.Obj("pods", "agentops-mcp-k8s-admin-7f-xyz", "1", `{"containers":[{"name":"m","image":"example/mcp:1"}]}`, `{"phase":"Running"}`),
		coretest.Obj("cronjobs", "agentops-housekeeping", "1",
			`{"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"h","image":"example/housekeeping:1"}]}}}}}`, ""),
		coretest.Obj("agentprofiles", "ops", "1", `{"repository":{"url":"https://git.example.org/ops.git"}}`, ""),
	), nil)
	manager := findComponent(topo, "manager/manager")
	if manager == nil || manager.Workload != "deployments/agentops-manager" || manager.Count != 1 {
		t.Fatalf("the manager is a component with its pod counted: %+v", manager)
	}
	for id, image := range map[string]string{
		"context-sync/context-sync": "example/context-sync:1",
		"egress-proxy/egress-proxy": "example/egress-proxy:1",
	} {
		if c := findComponent(topo, id); c == nil || c.Image != image || c.Count != 0 {
			t.Fatalf("a sidecar is a component before any pod runs it: %s %+v", id, c)
		}
	}
	tg := findComponent(topo, "channel-adapter/telegram")
	if tg == nil || tg.Workload != "deployments/agentops-adapter-telegram" || tg.Health != kernel.HealthBad || tg.Reason != "ImagePull" {
		t.Fatalf("an adapter's health is its CR's own condition: %+v", tg)
	}
	if c := findComponent(topo, "signal-adapter/console"); c == nil || c.ServedBy != "channel-adapter/console" || c.Workload != "" {
		t.Fatalf("an externally served adapter runs in its server's process: %+v", c)
	}
	if c := findComponent(topo, "gateway/telegram"); c == nil || c.Image != "example/gateway-telegram:1" {
		t.Fatalf("the gateway: %+v", c)
	}
	if c := findComponent(topo, "mcp-server/kubernetes"); c == nil || c.Workload != "deployments/agentops-mcp-k8s" ||
		len(c.Implements) != 1 || c.Implements[0] != "mcpconfigs/k8s-api" {
		t.Fatalf("an MCP server is named by its key and runs as the deployment its URL names: %+v", c)
	}
	if c := findComponent(topo, "workload/agentops-mcp-k8s-admin"); c == nil || c.Count != 1 {
		t.Fatalf("an unrecognised deployment is drawn, and its pod is not credited to a shorter name: %+v", c)
	}
	if c := findComponent(topo, "housekeeping/housekeeping"); c == nil || c.Workload != "cronjobs/agentops-housekeeping" || c.Image == "" {
		t.Fatalf("housekeeping is its CronJob: %+v", c)
	}
	if c := findComponent(topo, "repository/https://git.example.org/ops.git"); c == nil || c.Implements[0] != "agentprofiles/ops" {
		t.Fatalf("a profile's repository: %+v", c)
	}
	if p := findPod(topo, "agentops-manager-5d9-abc"); p.Component != "manager/manager" || p.ClusterNode != "node-1" {
		t.Fatalf("a pod joins the component it runs: %+v", p)
	}
}

func TestRuntimeEdgeRunsFromThePipelineAndConversationsAreDrawn(t *testing.T) {
	topo := BuildTopology(coretest.NewCache(t,
		coretest.Obj("agentprofiles", "ops", "1", `{"runtimeRef":{"name":"legacy"}}`, ""),
		coretest.Obj("agentruntimes", "claude", "1", `{"image":"x:1"}`, ""),
		coretest.Obj("agentruntimes", "legacy", "1", `{"image":"x:1"}`, ""),
		coretest.Obj("pipelines", "p1", "1", `{"profileRef":{"name":"ops"},"runtimeRef":{"name":"claude"}}`, ""),
		coretest.Obj("pipelines", "p2", "1", `{"profileRef":{"name":"ops"}}`, ""),
		coretest.Obj("conversations", "c1", "1", `{"profileRef":{"name":"ops"},"pipelineRef":{"name":"p1"}}`,
			`{"phase":"Working","runtimePod":"agentops-conv-c1"}`),
	), nil)
	if hasEdge(topo, "pipelines/p1", "agentruntimes/claude") == nil {
		t.Fatal("the Pipeline's own runtime")
	}
	if hasEdge(topo, "pipelines/p2", "agentruntimes/legacy") == nil {
		t.Fatal("the profile's deprecated runtime, drawn from the Pipeline")
	}
	for _, e := range topo.Edges {
		if e.From == "agentprofiles/ops" {
			t.Fatalf("no edge runs from a profile to a runtime: %+v", e)
		}
	}
	conv := findNode(topo, "conversations", "c1")
	if conv == nil || conv.Phase != "Working" || conv.RuntimePod != "pods/agentops-conv-c1" {
		t.Fatalf("a conversation is a Model node: %+v", conv)
	}
	if e := hasEdge(topo, "pipelines/p1", "conversations/c1"); e == nil || e.Kind != "opened" {
		t.Fatalf("the pipeline that opened it: %+v", e)
	}
}

func TestTheConsoleAdapterRunsAsTheConsoleBackendWorkload(t *testing.T) {
	console := coretest.Obj("channeladapters", "my-console", "1", `{"image":"example/console-backend:1"}`, coretest.Cond("Ready", "True", ""))
	console.Metadata.Labels = map[string]string{"app.kubernetes.io/name": "agentops-console"}
	topo := BuildTopology(coretest.NewCache(t,
		console,
		coretest.Obj("deployments", "agentops-console-backend", "1", `{"template":{"spec":{"containers":[{"name":"a","image":"example/console-backend:1"}]}}}`, ""),
	), nil)
	c := findComponent(topo, "channel-adapter/my-console")
	if c == nil || c.Workload != "deployments/agentops-console-backend" {
		t.Fatalf("the console's adapter runs as agentops-console-backend whatever its CR is called: %+v", c)
	}
}
