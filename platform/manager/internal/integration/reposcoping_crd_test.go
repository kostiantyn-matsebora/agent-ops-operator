// per-repo-scoping (#639): the CEL on CoordinatorAgentEntry's `repos` and
// `subPath` — mutual exclusivity and requiring `workspace: shared` — plus
// the admission-success case. Format/no-".." validation on `subPath` is a
// reconcile-time check (coordinators.go), not CEL here: see the CEL-budget
// note on the field itself.
package integration

import (
	"context"
	"testing"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

func TestCoordinatorReposAndSubPathAreMutuallyExclusive(t *testing.T) {
	mkProfile(t, "co-repos-both-prof")
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-repos-both", ns
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "co-repos-both-prof"}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
		Repos:         []string{"app"}, SubPath: "src",
	}}
	mustRefuse(t, co, "mutually exclusive")
}

func TestCoordinatorReposRequiresWorkspaceShared(t *testing.T) {
	mkProfile(t, "co-repos-own-prof")
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-repos-own", ns
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "co-repos-own-prof"}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		// Workspace left at its default ("own") — the field under test.
		Repos: []string{"app"},
	}}
	mustRefuse(t, co, "workspace: shared")
}

func TestCoordinatorSubPathRequiresWorkspaceShared(t *testing.T) {
	mkProfile(t, "co-subpath-own-prof")
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-subpath-own", ns
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "co-subpath-own-prof"}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		SubPath:       "src",
	}}
	mustRefuse(t, co, "workspace: shared")
}

// A `repos` selector on a `workspace: shared` entry admits — the owner's
// own repository list is a readiness question, not an admission one.
func TestCoordinatorReposWithWorkspaceSharedAdmits(t *testing.T) {
	mkProfile(t, "co-repos-ok-prof")
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-repos-ok", ns
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "co-repos-ok-prof"}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
		Repos:         []string{"app", "infra"},
	}}
	if err := k8sClient.Create(context.Background(), co); err != nil {
		t.Fatalf("a repos selector on a shared entry must admit: %v", err)
	}
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), co) })
}

func TestCoordinatorSubPathWithWorkspaceSharedAdmits(t *testing.T) {
	mkProfile(t, "co-subpath-ok-prof")
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-subpath-ok", ns
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "co-subpath-ok-prof"}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name: "backend", Description: "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
		SubPath:       "services/billing",
	}}
	if err := k8sClient.Create(context.Background(), co); err != nil {
		t.Fatalf("a subPath selector on a shared entry must admit: %v", err)
	}
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), co) })
}
