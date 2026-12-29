// per-repo-scoping (#639): a `repos` selector is judged against the
// repositories a member conversation will actually check out — which, for
// a Coordinator with no inline `repositories`, come from its profile
// (capspec.ResolveRepositories), not from its resolved capability's own
// `Repositories` field alone. Found live on a k3d cluster: a Coordinator
// naming its repositories only through `profileRef` went Ready=False on a
// `repos` selector the profile's own list satisfied.
package integration

import (
	"context"
	"testing"

	apimeta "k8s.io/apimachinery/pkg/api/meta"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

func TestCoordinatorReposResolvesOwnerRepositoriesFromTheProfile(t *testing.T) {
	p := &agentopsv1alpha1.AgentProfile{}
	p.Name, p.Namespace = "co-repos-prof-list-prof", ns
	p.Spec.Repositories = mrwRepos() // app, infra — no inline repositories on the Coordinator itself
	p.Spec.Agent = "tester"
	p.Spec.MaxTurns = 5
	p.Spec.OutputFormat = agentopsv1alpha1.OutputFormatNone
	if err := k8sClient.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}

	mkProfile(t, "co-repos-prof-list-backend-prof")
	mkCapability(t, "co-repos-prof-list-backend-cap", "co-repos-prof-list-backend-prof")
	if c := reconcileCapability(t, "co-repos-prof-list-backend-cap"); !apimeta.IsStatusConditionTrue(c.Status.Conditions, "Ready") {
		t.Fatalf("capability must be Ready: %+v", c.Status.Conditions)
	}

	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-repos-prof-list", ns
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "co-repos-prof-list-prof"}
	co.Spec.Persistence = &agentopsv1alpha1.PipelinePersistence{
		Workspace: &agentopsv1alpha1.PersistenceBinding{ClaimName: "co-repos-prof-list-claim"},
	}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name:          "backend",
		Description:   "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "co-repos-prof-list-backend-cap"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
		Repos:         []string{"app"},
	}}
	if err := k8sClient.Create(context.Background(), co); err != nil {
		t.Fatal(err)
	}
	if got := reconcileCoordinator(t, "co-repos-prof-list"); !apimeta.IsStatusConditionTrue(got.Status.Conditions, "Ready") {
		t.Fatalf("a repos selector naming a repository the PROFILE resolves must stay Ready: %+v", got.Status.Conditions)
	}
}
