package integration

// The chart-rendered Coordinator, applied to a real API server and read by the
// real reconciler and ingest path. A render assertion alone cannot show that the
// CRD accepts the object or that the manager acts on it.

import (
	"context"
	"strings"
	"testing"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/yaml"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// chartCoordinator renders the chart's Coordinator with two private-capable
// repositories and one shared member, then rewires only the refs this suite's
// namespace cannot hold. Everything the chart values drive is kept as rendered.
func chartCoordinator(t *testing.T, name string, extra ...string) *agentopsv1alpha1.Coordinator {
	t.Helper()
	mkBareProfile(t, name+"-prof")
	capability := &agentopsv1alpha1.AgentCapability{}
	capability.Name, capability.Namespace = name+"-cap", ns
	capability.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: name + "-prof"}
	capability.Spec.WorkingDir = "infra"
	if err := k8sClient.Create(context.Background(), capability); err != nil {
		t.Fatal(err)
	}
	if c := reconcileCapability(t, capability.Name); !apimeta.IsStatusConditionTrue(c.Status.Conditions, "Ready") {
		t.Fatalf("a capability naming workingDir and no repositories must be Ready: %+v", c.Status.Conditions)
	}

	out := helmTemplate(t, append([]string{
		"--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.repositories[0].name=app",
		"--set", "coordinator.repositories[0].url=https://example.com/app.git",
		"--set", "coordinator.repositories[1].name=infra",
		"--set", "coordinator.repositories[1].url=git@example.com:org/infra.git",
		"--set", "coordinator.repositories[1].auth.type=ssh",
		"--set", "coordinator.repositories[1].auth.secretRef.name=deploy-key",
		"--set", "coordinator.agents[0].name=backend",
		"--set", "coordinator.agents[0].description=edits the service code",
		"--set", "coordinator.agents[0].capability=" + capability.Name,
		"--set", "coordinator.agents[0].workspace=shared",
	}, extra...)...)
	var co agentopsv1alpha1.Coordinator
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	if err := yaml.UnmarshalStrict([]byte(doc), &co); err != nil {
		t.Fatalf("rendered Coordinator did not parse: %v\n%s", err, doc)
	}
	co.Name, co.Namespace, co.Labels = name, ns, nil
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: name + "-prof"}
	co.Spec.SignalSourceRefs = []agentopsv1alpha1.ObjectRef{{Name: name + "-src"}}
	co.Spec.ChannelRefs, co.Spec.Toolsets, co.Spec.MCPConfigs = nil, nil, nil
	mkSignalSource(t, name+"-src", name+"-adapter", "")
	if err := k8sClient.Create(context.Background(), &co); err != nil {
		t.Fatalf("the API server refused the rendered Coordinator: %v", err)
	}
	return reconcileCoordinator(t, name)
}

func mkBareProfile(t *testing.T, name string) {
	t.Helper()
	p := &agentopsv1alpha1.AgentProfile{}
	p.Name, p.Namespace = name, ns
	p.Spec.SystemPrompt = "coordinate"
	p.Spec.OutputFormat = "blocks"
	if err := k8sClient.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func TestChartCoordinatorWithSharedEntryAndNoClaimIsNotReady(t *testing.T) {
	co := chartCoordinator(t, "chart-co-noclaim")
	ready := apimeta.FindStatusCondition(co.Status.Conditions, "Ready")
	if ready == nil || ready.Status != "False" ||
		!strings.Contains(ready.Message, "agents[backend]: workspace: shared requires a workspace claim") {
		t.Fatalf("Ready must be False naming the entry: %+v", co.Status.Conditions)
	}
}

func TestChartCoordinatorRootChecksOutItsRepositoriesOnItsClaim(t *testing.T) {
	co := chartCoordinator(t, "chart-co-claim",
		"--set", "coordinator.persistence.workspace.claimName=root-ws")
	if !apimeta.IsStatusConditionTrue(co.Status.Conditions, "Ready") {
		t.Fatalf("a claimed root with a shared entry must be Ready: %+v", co.Status.Conditions)
	}

	rec := postSignal(t, apiServer().Handler(), testMasterToken, "chart-co-claim-src", []map[string]any{
		{"initiationId": "chart-co-1", "labels": map[string]string{"alertname": "ChartRoot"}, "payload": "boom"},
	})
	if rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsFromCoordinator(t, "chart-co-claim")
	if len(convs) != 1 {
		t.Fatalf("want 1 root conversation, got %d", len(convs))
	}
	spec := convs[0].Spec
	if spec.WorkspaceClaimName != "root-ws" || spec.WorkingDir != "" {
		t.Errorf("claim/workingDir = %q/%q, want root-ws and the workspace root", spec.WorkspaceClaimName, spec.WorkingDir)
	}
	if len(spec.Repositories) != 2 || spec.Repositories[0].Name != "app" || spec.Repositories[1].Name != "infra" {
		t.Fatalf("the root must snapshot both repositories, got %+v", spec.Repositories)
	}
	if auth := spec.Repositories[1].Auth; auth == nil || auth.SecretRef.Name != "deploy-key" {
		t.Errorf("the root must keep the repository credential ref, got %+v", auth)
	}
}
