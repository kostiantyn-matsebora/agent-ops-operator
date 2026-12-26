package wiring_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/trigger"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/modtest"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := agentopsv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func noLayoutProblem(context.Context, client.Reader, string, agentopsv1alpha1.AgentCapabilitySpec) (string, string, bool) {
	return "", "", false
}

func depsOver(c client.Client) wiring.Deps {
	return wiring.Deps{
		Client: c, Reader: c,
		Namespaces:      kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"},
		WorkspaceLayout: noLayoutProblem,
	}
}

// composed is the wiring module started alone over the memory bus.
func composed(t *testing.T, c client.Client) *modtest.Host {
	t.Helper()
	h := modtest.New(t)
	h.Compose(wiring.Name, wiring.Entry(depsOver(c)))
	return h
}

func decodeResolved(t *testing.T, c client.Client, name string) *httptest.ResponseRecorder {
	t.Helper()
	h := composed(t, c)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/pipelines/"+name+"/resolved", http.NoBody)
	req.SetPathValue(trigger.PathPipelineName, name)
	rec := httptest.NewRecorder()
	httptransport.Query(h.Env().Queries, trigger.DecodePipelineResolved, httptransport.EncodeJSON[contract.PipelineResolved])(rec, req)
	return rec
}

func mustUnmarshal(t *testing.T, body []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
}

// The module start test: the module composes alone over the memory bus, its
// commands and query are reachable by name, and an absent module refuses.

func TestTheWiringModuleStartsAloneAndAnswersItsQuery(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).Build()
	h := composed(t, c)

	_, err := modtest.Ask[contract.PipelineResolvedQuery, contract.PipelineResolved](h, wiring.Name,
		contract.PipelineResolvedQuery{Name: "nope"})
	if kernel.CodeOf(err) != kernel.CodeNotFound {
		t.Fatalf("an unknown pipeline is not_found through the module: %v", err)
	}
}

func TestTheWiringModuleReconcilesAPipelineThroughItsCommand(t *testing.T) {
	p := &agentopsv1alpha1.Pipeline{}
	p.Name, p.Namespace = "p1", "agent-ops"
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "ghost"}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(p).WithStatusSubresource(p).Build()
	h := composed(t, c)

	if _, err := modtest.Send[contract.ReconcilePipeline, contract.ReconcileResult](h, wiring.Name,
		contract.ReconcilePipeline{Name: "p1", Namespace: "agent-ops"}); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Pipeline
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(p), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Status.Conditions) == 0 || got.Status.Conditions[0].Reason != "MissingReferences" {
		t.Fatalf("a dangling profile ref must set Ready=False/MissingReferences: %+v", got.Status.Conditions)
	}
}

func TestAnAbsentWiringModuleRefuses(t *testing.T) {
	h := modtest.New(t) // nothing composed
	_, err := modtest.Send[contract.ReconcilePipeline, contract.ReconcileResult](h, wiring.Name,
		contract.ReconcilePipeline{Name: "p1", Namespace: "agent-ops"})
	if !errors.Is(err, kernel.ErrModuleAbsent) {
		t.Fatalf("a call to an absent module must refuse with ErrModuleAbsent, got %v", err)
	}
}

func TestTheWiringModuleRefusesToComposeWithoutItsDependencies(t *testing.T) {
	entry := wiring.Entry(wiring.Deps{})
	if _, err := entry(modtest.New(t).Env()); err == nil {
		t.Fatal("an entry missing its client, reader and workspace rule must fail at composition, not at the first call")
	}
}

func TestTheWiringModuleReturnsItsReconcilersAsTriggers(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).Build()
	triggers, err := wiring.Entry(depsOver(c))(modtest.New(t).Env())
	if err != nil {
		t.Fatal(err)
	}
	if len(triggers) != 2 {
		t.Fatalf("triggers = %d, want the Pipeline and AgentCapability reconcilers", len(triggers))
	}
}

// handlePipelineResolved is the console's ONE way to see the composed
// allowlist without reimplementing composition itself — every branch here is
// a way that composition can be partial: a ref that resolves, one that
// doesn't, and no refs at all.

func TestHandlePipelineResolvedUnknownPipeline(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).Build()

	rec := decodeResolved(t, c, "nope")
	if rec.Code != 404 {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestHandlePipelineResolvedMissingProfileIsUnresolvedNotAnError(t *testing.T) {
	p := &agentopsv1alpha1.Pipeline{}
	p.Name, p.Namespace = "p1", "agent-ops"
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "ghost"}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(p).Build()
	rec := decodeResolved(t, c, "p1")
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out contract.PipelineResolved
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	if len(out.Unresolved) != 1 || out.Unresolved[0] != "AgentProfile/ghost" {
		t.Fatalf("unresolved profile: %+v", out.Unresolved)
	}
	if out.Runtime != "" {
		t.Fatalf("no profile resolved: runtime must stay empty, got %q", out.Runtime)
	}
	if out.AllowedTools == nil || len(out.AllowedTools) != 0 {
		t.Fatalf("no toolsets bound: AllowedTools must be an empty list, not nil: %#v", out.AllowedTools)
	}
}

func TestHandlePipelineResolvedComposesToolsetsAndMCPConfigs(t *testing.T) {
	prof := &agentopsv1alpha1.AgentProfile{}
	prof.Name, prof.Namespace = "prof", "agent-ops"

	ts := &agentopsv1alpha1.MCPToolset{}
	ts.Name, ts.Namespace = "ts1", "agent-ops"
	ts.Spec.Tools = []string{"Read", "Bash(git:*)"}

	cfg := &agentopsv1alpha1.MCPConfig{}
	cfg.Name, cfg.Namespace = "mc1", "agent-ops"
	cfg.Spec.Servers = map[string]agentopsv1alpha1.MCPServer{"z-server": {}, "a-server": {}}

	p := &agentopsv1alpha1.Pipeline{}
	p.Name, p.Namespace = "p1", "agent-ops"
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "prof"}
	p.Spec.Toolsets = &agentopsv1alpha1.ToolsetBinding{
		Mode: "merge",
		Refs: []agentopsv1alpha1.ObjectRef{{Name: "ts1"}, {Name: "missing-ts"}},
	}
	p.Spec.MCPConfigs = &agentopsv1alpha1.ToolingBinding{
		Refs: []agentopsv1alpha1.ObjectRef{{Name: "mc1"}, {Name: "missing-mc"}},
	}

	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(p, prof, ts, cfg).Build()
	rec := decodeResolved(t, c, "p1")
	var out contract.PipelineResolved
	mustUnmarshal(t, rec.Body.Bytes(), &out)

	if out.Runtime != "default" {
		t.Fatalf("no runtime named anywhere: want the bootstrap fallback \"default\", got %q", out.Runtime)
	}
	if len(out.AllowedTools) != 2 || out.AllowedTools[0] != "Read" || out.AllowedTools[1] != "Bash(git:*)" {
		t.Fatalf("composed allowlist: %+v", out.AllowedTools)
	}
	if len(out.MCPServers) != 2 || out.MCPServers[0] != "a-server" || out.MCPServers[1] != "z-server" {
		t.Fatalf("mcp servers must be sorted: %+v", out.MCPServers)
	}
	wantUnresolved := map[string]bool{"MCPToolset/missing-ts": true, "MCPConfig/missing-mc": true}
	if len(out.Unresolved) != 2 || !wantUnresolved[out.Unresolved[0]] || !wantUnresolved[out.Unresolved[1]] {
		t.Fatalf("unresolved refs: %+v", out.Unresolved)
	}
}
