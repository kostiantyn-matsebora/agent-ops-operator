package controller

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

func fakeCoordinatorClient(t *testing.T, objs ...runtime.Object) *fake.ClientBuilder {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	assignUIDs(objs)
	return fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...)
}

// allCoordinatorRequests lists every Coordinator in the given namespace, and
// only that namespace — the requeue-all mapping fans out per-namespace, never
// cluster-wide.
func TestAllCoordinatorRequestsListsOnlyTheNamespace(t *testing.T) {
	inNS := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co-a", Namespace: "ns-a"}}
	otherNS := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co-b", Namespace: "ns-b"}}
	c := fakeCoordinatorClient(t, inNS, otherNS).Build()

	reqs := allCoordinatorRequests(context.Background(), c, "ns-a")
	if len(reqs) != 1 || reqs[0].Name != "co-a" || reqs[0].Namespace != "ns-a" {
		t.Fatalf("expected exactly co-a/ns-a, got %+v", reqs)
	}
}

// A namespace with no Coordinators requeues nothing.
func TestAllCoordinatorRequestsEmptyNamespace(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	if reqs := allCoordinatorRequests(context.Background(), c, "ns-empty"); len(reqs) != 0 {
		t.Fatalf("expected no requests, got %+v", reqs)
	}
}

// A List that cannot resolve the CoordinatorList kind fails quietly: no
// panic, no requests, so a mapping event that hits it drops the reconcile
// rather than crashing the manager.
func TestAllCoordinatorRequestsListErrorReturnsNil(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).Build()
	if reqs := allCoordinatorRequests(context.Background(), c, "ns-a"); reqs != nil {
		t.Fatalf("expected nil requests when List fails, got %+v", reqs)
	}
}

// Reconcile on a Coordinator already gone (deleted between the event and the
// reconcile) returns no error — the same client.IgnoreNotFound shape every
// reconciler in this package takes.
func TestCoordinatorReconcileMissingObjectReturnsNilError(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	rc := &CoordinatorReconciler{Client: c}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "ns-a", Name: "missing"}}
	if _, err := rc.Reconcile(context.Background(), req); err != nil {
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

	got := sharedWorkspaceProblems(context.Background(), c, co, runtimepod.Config{})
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
	if got := sharedWorkspaceProblems(context.Background(), c, co, runtimepod.Config{}); got != nil {
		t.Fatalf("want nil, got %v", got)
	}
}

// A `shared` entry on a root resolving no workspace claim is named once per entry.
func TestSharedWorkspaceProblemsNamesEachSharedEntryWithoutAClaim(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	got := sharedWorkspaceProblems(context.Background(), c, sharedEntryCoordinator(), runtimepod.Config{})
	if len(got) != 2 ||
		got[0] != "agents[backend]: workspace: shared requires a workspace claim, none resolves" ||
		got[1] != "agents[frontend]: workspace: shared requires a workspace claim, none resolves" {
		t.Fatalf("got %v", got)
	}
}

// The release's default workspace claim satisfies a `shared` entry.
func TestSharedWorkspaceProblemsReleaseDefaultClaimResolves(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	got := sharedWorkspaceProblems(context.Background(), c, sharedEntryCoordinator(), runtimepod.Config{WorkspacePVC: "agentops-workspace"})
	if got != nil {
		t.Fatalf("want nil, got %v", got)
	}
}

// An agents[] entry naming neither ref is refused at admission by CEL
// (integration test), so the default case in coordinatorEntryProblems is
// reachable only through a client that skips that validation — exactly what
// a fake client is.
func TestCoordinatorEntryProblemsNeitherRefIsUnreachableBranch(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	entry := agentopsv1alpha1.CoordinatorAgentEntry{Name: "neither", Description: "names nothing"}
	got := coordinatorEntryProblems(context.Background(), c, "ns-a", entry, map[string]bool{}, runtimepod.Config{})
	want := "agents[neither]: capabilityRef or coordinatorRef"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("coordinatorEntryProblems(neither ref) = %v, want [%q]", got, want)
	}
}

func readyCapability(name string) *agentopsv1alpha1.AgentCapability {
	capability := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns-a"}}
	capability.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}
	return capability
}

// coordinatorEntryProblems names a missing capability, an unready one, and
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
		got := coordinatorEntryProblems(context.Background(), c, "ns-a", entry, map[string]bool{}, runtimepod.Config{})
		if want == "" && len(got) != 0 || want != "" && (len(got) != 1 || got[0] != want) {
			t.Fatalf("ref %s: got %v, want %q", ref, got, want)
		}
	}
}

// A coordinatorRef is reported missing, as a cycle, or not ready, and a Ready
// nested Coordinator is accepted.
func TestCoordinatorEntryProblemsCoordinatorRef(t *testing.T) {
	good := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "good", Namespace: "ns-a"}}
	good.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: "cap-ok"}
	bad := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "bad", Namespace: "ns-a"}}
	c := fakeCoordinatorClient(t, readyCapability("cap-ok"), good, bad).Build()
	run := func(ref string, visited map[string]bool) []string {
		entry := agentopsv1alpha1.CoordinatorAgentEntry{Name: "e", CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: ref}}
		return coordinatorEntryProblems(context.Background(), c, "ns-a", entry, visited, runtimepod.Config{})
	}
	if got := run("good", map[string]bool{}); len(got) != 0 {
		t.Fatalf("ready nested coordinator: got %v", got)
	}
	if got := run("gone", map[string]bool{}); len(got) != 1 || got[0] != "agents[e]: coordinator/gone" {
		t.Fatalf("missing: got %v", got)
	}
	if got := run("good", map[string]bool{"good": true}); len(got) != 1 || got[0] != "agents[e]: coordinator/good cycle" {
		t.Fatalf("cycle: got %v", got)
	}
	if got := run("bad", map[string]bool{}); len(got) != 1 || got[0] != "agents[e]: coordinator/bad not ready" {
		t.Fatalf("not ready: got %v", got)
	}
}

// coordinatorProblems names every dangling reference of one Coordinator.
func TestCoordinatorProblemsNamesEveryDanglingReference(t *testing.T) {
	c := fakeCoordinatorClient(t).Build()
	co := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co", Namespace: "ns-a"}}
	co.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: "cap-gone"}
	co.Spec.SignalSourceRefs = []agentopsv1alpha1.ObjectRef{{Name: "src"}}
	co.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan"}}
	co.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{Name: "e", CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-x"}}}
	got := coordinatorProblems(context.Background(), c, co, map[string]bool{}, runtimepod.Config{})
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
	if got := coordinatorProblems(context.Background(), c, none, map[string]bool{}, runtimepod.Config{}); len(got) != 1 || got[0] != "profileRef or capabilityRef" {
		t.Fatalf("got %v", got)
	}
	unready := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co", Namespace: "ns-a"}}
	unready.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: "cap-unready"}
	if got := coordinatorProblems(context.Background(), c, unready, map[string]bool{}, runtimepod.Config{}); len(got) != 1 || got[0] != "agentcapability/cap-unready not ready" {
		t.Fatalf("got %v", got)
	}
}
