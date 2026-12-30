package handler

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/runtimepod"
)

func fakeCoordinatorClient(t *testing.T, objs ...runtime.Object) *fake.ClientBuilder {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		if mo, ok := o.(metav1.Object); ok && mo.GetUID() == "" {
			mo.SetUID(types.UID(mo.GetName()))
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...)
}

// coordinators is the handler over a client and a runtime config, with no
// capability-refs rule beyond "everything resolves" — the wiring module's own
// rule is tested where it lives.
func coordinators(c client.Client, cfg runtimepod.Config) *Coordinators {
	return &Coordinators{
		Client: c,
		WorkspaceClaim: func(pipeline string, p *agentopsv1alpha1.PipelinePersistence) string {
			_, workspace := runtimepod.ResolvePersistence(pipeline, p, cfg)
			return workspace
		},
		CapabilityRefs: func(context.Context, client.Reader, string, agentopsv1alpha1.AgentCapabilitySpec) []string {
			return nil
		},
	}
}

// Reconcile on a Coordinator already gone (deleted between the event and the
// reconcile) returns no error — the same client.IgnoreNotFound shape every
// reconciler in this package takes.
func TestCoordinatorReconcileMissingObjectReturnsNilError(t *testing.T) {
	h := coordinators(fakeCoordinatorClient(t).Build(), runtimepod.Config{})
	if _, err := h.Reconcile(contract.ReconcileCoordinator{Namespace: "ns-a", Name: "missing"}); err != nil {
		t.Fatalf("Reconcile(missing) = %v, want nil", err)
	}
}

// sharedWorkspaceProblems (member-workspace-sharing design D3) leaves a
// Coordinator alone when its OWN capability does not resolve: that failure
// is already named under "MissingReferences" by wiring/handler.MissingCapabilityRefs
// (or the dangling-AgentRef branch above it), and restating it here as a
// missing workspace claim would be a second rule for the same fact. A
// dangling capabilityRef on the Coordinator's own root, alongside an
// agents[] entry declaring workspace: shared, must make
// dispatch.ResolveCapability fail and sharedWorkspaceProblems report nothing.
func TestSharedWorkspaceProblemsReturnsNilWhenOwnCapabilityDoesNotResolve(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-a", "ns-a"
	co.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: "no-such-capability"}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name:          "backend",
		Description:   "edits the service code",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
		Workspace:     agentopsv1alpha1.WorkspaceShared,
	}}

	got := coordinators(c, runtimepod.Config{}).sharedWorkspaceProblems(context.Background(), c, co)
	if got != nil {
		t.Fatalf("sharedWorkspaceProblems must report nothing when the Coordinator's own capability fails to resolve, got %v", got)
	}
}

func sharedEntryCoordinator() *agentopsv1alpha1.Coordinator {
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-a", "ns-a"
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "profile-a"}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{
		{Name: "isolated", Description: "own workspace", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-a"}},
		{Name: "backend", Description: "edits the service code", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-b"}, Workspace: agentopsv1alpha1.WorkspaceShared},
		{Name: "frontend", Description: "edits the ui", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-c"}, Workspace: agentopsv1alpha1.WorkspaceShared},
	}
	return co
}

// No entry declaring `shared` means nothing to check.
func TestSharedWorkspaceProblemsNoSharedEntryReportsNothing(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	co := sharedEntryCoordinator()
	co.Spec.Agents = co.Spec.Agents[:1]
	if got := coordinators(c, runtimepod.Config{}).sharedWorkspaceProblems(context.Background(), c, co); got != nil {
		t.Fatalf("want nil, got %v", got)
	}
}

// A `shared` entry on a root resolving no workspace claim is named once per entry.
func TestSharedWorkspaceProblemsNamesEachSharedEntryWithoutAClaim(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	got := coordinators(c, runtimepod.Config{}).sharedWorkspaceProblems(context.Background(), c, sharedEntryCoordinator())
	if len(got) != 2 ||
		got[0] != "agents[backend]: workspace: shared requires a workspace claim, none resolves" ||
		got[1] != "agents[frontend]: workspace: shared requires a workspace claim, none resolves" {
		t.Fatalf("got %v", got)
	}
}

// The release's default workspace claim satisfies a `shared` entry.
func TestSharedWorkspaceProblemsReleaseDefaultClaimResolves(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	got := coordinators(c, runtimepod.Config{WorkspacePVC: "agentops-workspace"}).sharedWorkspaceProblems(context.Background(), c, sharedEntryCoordinator())
	if got != nil {
		t.Fatalf("want nil, got %v", got)
	}
}

// An agents[] entry naming neither ref is refused at admission by CEL
// (integration test), so the default case in entryProblems is
// reachable only through a client that skips that validation — exactly what
// a fake client is.
func TestCoordinatorEntryProblemsNeitherRefIsUnreachableBranch(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	entry := agentopsv1alpha1.CoordinatorAgentEntry{Name: "neither", Description: "names nothing"}
	got := coordinators(c, runtimepod.Config{}).entryProblems(context.Background(), c, "ns-a", entry, domain.Path{})
	want := "agents[neither]: capabilityRef or coordinatorRef"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("entryProblems(neither ref) = %v, want [%q]", got, want)
	}
}

func readyCapability(name string) *agentopsv1alpha1.AgentCapability {
	capability := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns-a"}}
	capability.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}
	return capability
}

// per-repo-scoping (#639): scopedWorkspaceProblems judges a `repos`
// selector against the Coordinator's OWN resolved capability, the same
// "own root" simplification sharedWorkspaceProblems already makes.
func reposEntryCoordinator(repos ...string) *agentopsv1alpha1.Coordinator {
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-a", "ns-a"
	co.Spec.Repositories = []agentopsv1alpha1.RepositoryEntry{
		{Name: "app", URL: "https://example.com/app.git"},
		{Name: "infra", URL: "https://example.com/infra.git"},
	}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{
		{Name: "backend", Description: "edits the service code",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
			Workspace:     agentopsv1alpha1.WorkspaceShared, Repos: repos},
	}
	return co
}

// No entry naming a `repos` selector means nothing to check.
func TestScopedWorkspaceProblemsNoReposEntryReportsNothing(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	co := reposEntryCoordinator()
	co.Spec.Agents[0].Repos = nil
	if got := coordinators(c, runtimepod.Config{}).scopedWorkspaceProblems(context.Background(), c, co); got != nil {
		t.Fatalf("want nil, got %v", got)
	}
}

// A repos entry naming something the Coordinator's own root does not check
// out is named once, with the offending name and the resolved list.
func TestScopedWorkspaceProblemsUnknownRepoNamed(t *testing.T) {
	c := fakeCoordinatorClient(t, readyCapability("cap-backend")).Build()
	co := reposEntryCoordinator("app", "docs")
	got := coordinators(c, runtimepod.Config{}).scopedWorkspaceProblems(context.Background(), c, co)
	if len(got) != 1 || got[0] != `agents[backend]: repos names "docs", which the workspace owner does not check out, owner has [app, infra]` {
		t.Fatalf("got %v", got)
	}
}

// A root resolving fewer than two repositories has no name-level
// subdirectory for a `repos` selector to isolate.
func TestScopedWorkspaceProblemsTooFewOwnerRepositories(t *testing.T) {
	c := fakeCoordinatorClient(t, readyCapability("cap-backend")).Build()
	co := reposEntryCoordinator("app")
	co.Spec.Repositories = co.Spec.Repositories[:1]
	got := coordinators(c, runtimepod.Config{}).scopedWorkspaceProblems(context.Background(), c, co)
	if len(got) != 1 {
		t.Fatalf("got %v, want one problem naming too few repositories", got)
	}
}

// A member's own workingDir outside the repos selection that also applies
// to it is named, even though every repo name itself resolves.
func TestScopedWorkspaceProblemsWorkingDirOutsideSelection(t *testing.T) {
	backend := readyCapability("cap-backend")
	backend.Spec.WorkingDir = "docs" // not in the entry's own repos: [app, infra]
	c := fakeCoordinatorClient(t, backend).Build()
	co := reposEntryCoordinator("app", "infra")
	co.Spec.Repositories = append(co.Spec.Repositories, agentopsv1alpha1.RepositoryEntry{Name: "docs", URL: "https://example.com/docs.git"})

	got := coordinators(c, runtimepod.Config{}).scopedWorkspaceProblems(context.Background(), c, co)
	if len(got) != 1 || got[0] != `agents[backend]: workingDir "docs" is outside the repos selector [app, infra]` {
		t.Fatalf("got %v", got)
	}
}

// An invalid `subPath` — absolute, or naming `..` — is named, checked at
// reconcile rather than by CEL (the field's own comment explains why).
func TestScopedWorkspaceProblemsInvalidSubPath(t *testing.T) {
	c := fakeCoordinatorClient(t, readyCapability("cap-backend")).Build()
	co := &agentopsv1alpha1.Coordinator{}
	co.Name, co.Namespace = "co-a", "ns-a"
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{
		{Name: "backend", Description: "edits the service code",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-backend"},
			Workspace:     agentopsv1alpha1.WorkspaceShared, SubPath: "../escape"},
	}
	got := coordinators(c, runtimepod.Config{}).scopedWorkspaceProblems(context.Background(), c, co)
	if len(got) != 1 || got[0] != `agents[backend]: subPath "../escape" must be relative and must not contain ".."` {
		t.Fatalf("got %v", got)
	}
}

// A valid selection — every repo named resolves, two or more repositories,
// no workingDir outside it — reports nothing.
func TestScopedWorkspaceProblemsValidSelectionReportsNothing(t *testing.T) {
	c := fakeCoordinatorClient(t, readyCapability("cap-backend")).Build()
	co := reposEntryCoordinator("app", "infra")
	if got := coordinators(c, runtimepod.Config{}).scopedWorkspaceProblems(context.Background(), c, co); got != nil {
		t.Fatalf("want nil, got %v", got)
	}
}

// entryProblems names a missing capability, an unready one, and
// accepts a Ready one.
func TestCoordinatorEntryProblemsCapabilityRef(t *testing.T) {
	notReady := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: "cap-unready", Namespace: "ns-a"}}
	c := fakeCoordinatorClient(t, readyCapability("cap-ok"), notReady).Build()
	cases := map[string]string{
		"cap-ok":      "",
		"cap-unready": "agents[e]: agentcapability/cap-unready not ready",
		"cap-gone":    "agents[e]: agentcapability/cap-gone",
	}
	for ref, want := range cases {
		entry := agentopsv1alpha1.CoordinatorAgentEntry{Name: "e", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: ref}}
		got := coordinators(c, runtimepod.Config{}).entryProblems(context.Background(), c, "ns-a", entry, domain.Path{})
		if want == "" && len(got) != 0 || want != "" && (len(got) != 1 || got[0] != want) {
			t.Fatalf("ref %s: got %v, want %q", ref, got, want)
		}
	}
}

// chart-coordinator-workspace: a `workspace: shared` entry's own capability
// may declare `workingDir` while carrying NO `repositories[]` of its own —
// it clones nothing, and the repository it starts in is the OWNER's, not a
// second copy restated here. entryProblems must accept it exactly as any
// other Ready capability, never re-deriving multi-repo-workspace's
// `WorkingDirNeedsRepositories` rule against this entry's empty list: that
// rule is the HOLDER's own (`WorkspaceLayoutProblem`, checked only on a
// Pipeline's or a Coordinator's OWN resolved capability), and
// AgentCapability's own Ready condition never runs it either
// (`internal/wiring/handler/agentcapability.go`).
func TestCoordinatorEntryProblemsSharedCapabilityWithWorkingDirAndNoRepositories(t *testing.T) {
	sharing := readyCapability("cap-shared")
	sharing.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "profile-a"}
	sharing.Spec.WorkingDir = "infra"
	c := fakeCoordinatorClient(t, sharing).Build()

	entry := agentopsv1alpha1.CoordinatorAgentEntry{
		Name: "backend", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-shared"},
		Workspace: agentopsv1alpha1.WorkspaceShared,
	}
	got := coordinators(c, runtimepod.Config{}).entryProblems(context.Background(), c, "ns-a", entry, domain.Path{})
	if len(got) != 0 {
		t.Fatalf("a shared entry's workingDir needs no repositories[] of its own, got %v", got)
	}
}

// A coordinatorRef is reported missing, as a cycle, or not ready, and a Ready
// nested Coordinator is accepted.
func TestCoordinatorEntryProblemsCoordinatorRef(t *testing.T) {
	good := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "good", Namespace: "ns-a"}}
	good.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: "cap-ok"}
	bad := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "bad", Namespace: "ns-a"}}
	c := fakeCoordinatorClient(t, readyCapability("cap-ok"), good, bad).Build()
	run := func(ref string, visited domain.Path) []string {
		entry := agentopsv1alpha1.CoordinatorAgentEntry{Name: "e", CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: ref}}
		return coordinators(c, runtimepod.Config{}).entryProblems(context.Background(), c, "ns-a", entry, visited)
	}
	if got := run("good", domain.Path{}); len(got) != 0 {
		t.Fatalf("ready nested coordinator: got %v", got)
	}
	if got := run("gone", domain.Path{}); len(got) != 1 || got[0] != "agents[e]: coordinator/gone" {
		t.Fatalf("missing: got %v", got)
	}
	if got := run("good", domain.Path{"good": true}); len(got) != 1 || got[0] != "agents[e]: coordinator/good cycle" {
		t.Fatalf("cycle: got %v", got)
	}
	if got := run("bad", domain.Path{}); len(got) != 1 || got[0] != "agents[e]: coordinator/bad not ready" {
		t.Fatalf("not ready: got %v", got)
	}
}

// problems names every dangling reference of one Coordinator.
func TestCoordinatorProblemsNamesEveryDanglingReference(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	co := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co", Namespace: "ns-a"}}
	co.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: "cap-gone"}
	co.Spec.SignalSourceRefs = []agentopsv1alpha1.ObjectRef{{Name: "src"}}
	co.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan"}}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{Name: "e", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-x"}}}
	got := coordinators(c, runtimepod.Config{}).problems(context.Background(), c, co, domain.Path{})
	want := []string{"agentcapability/cap-gone", "signalsource/src", "channel/chan", "agents[e]: agentcapability/cap-x"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// A Coordinator with no capability or profile, and one whose capability is
// not Ready, are each reported.
func TestCoordinatorProblemsRootCapability(t *testing.T) {
	notReady := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: "cap-unready", Namespace: "ns-a"}}
	c := fakeCoordinatorClient(t, notReady).Build()
	none := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co", Namespace: "ns-a"}}
	if got := coordinators(c, runtimepod.Config{}).problems(context.Background(), c, none, domain.Path{}); len(got) != 1 || got[0] != "profileRef or capabilityRef" {
		t.Fatalf("got %v", got)
	}
	unready := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co", Namespace: "ns-a"}}
	unready.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: "cap-unready"}
	if got := coordinators(c, runtimepod.Config{}).problems(context.Background(), c, unready, domain.Path{}); len(got) != 1 || got[0] != "agentcapability/cap-unready not ready" {
		t.Fatalf("got %v", got)
	}
}
