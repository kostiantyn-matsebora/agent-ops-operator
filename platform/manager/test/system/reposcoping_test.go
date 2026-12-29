//go:build system

// per-repo-scoping (#639): what only a REAL cluster adds to the unit
// (internal/kernel's sharedrepos_test.go, internal/coordination/handler's
// coordinators_test.go/verbs_test.go, internal/runtimes/handler/runtimepod's
// reposcoping_test.go) and envtest (internal/integration's
// reposcoping_crd_test.go/reposcoping_ready_test.go) tiers already pin: a
// REAL kubelet mounting the SAME workspace claim into an owner's pod and a
// `workspace: shared` member's pod with DIFFERENT VolumeMount sets, so an
// unselected repository of the owner's own tree is never present in the
// member's filesystem at all — never merely a path convention a cooperating
// agent could still read around — and the live deployed manager's own
// `/coordinate/invoke` HTTP surface refusing a bad selector exactly as its
// static `Ready` condition does.
//
// The stub runtime's own `read` directive (test/stubruntime) stands in for
// an editor, matching workspace_test.go's and membersharedworkspace_test.go's
// own pattern — this package holds no shell to exec a `cat` with.
package system

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// reposcopingFixture stands up one Coordinator whose root clones THREE real
// repositories — per-repo-scoping needs an owner resolving two or more
// before there is anything to narrow (kernel.CheckSharedRepos) — and three
// `agents[]` entries sharing that root's workspace by three different
// selector shapes: `repos`, `subPath`, and no selector at all. The owner's
// own first read proves the three-repository clone actually landed before
// any member shares it.
func reposcopingFixture(t *testing.T, e *Env, suffix string) (coordName string, root *agentopsv1alpha1.Conversation) {
	t.Helper()
	ctx := context.Background()
	rtName := "e2e-reposcope-rt-" + suffix
	domainCap := "e2e-reposcope-domain-" + suffix
	coordName = "e2e-reposcope-co-" + suffix
	srcName := "e2e-reposcope-src-" + suffix
	wsClaim := sharedWorkspacePVC(t, e, "e2e-reposcope-ws-"+suffix)

	urls := startGitFixture(ctx, t, e, "repoa", "repob", "repoc")

	mustCreate(t, e.K, longTTLStubRuntime(rtName))

	domainCapObj := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: domainCap}}
	domainCapObj.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: ProfileStub}
	domainCapObj.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: rtName}
	mustCreate(t, e.K, domainCapObj)

	mustCreate(t, e.K, source(srcName, "e2e", nil))
	entries := []agentopsv1alpha1.CoordinatorAgentEntry{
		{
			Name:          "repos-member",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: domainCap},
			Description:   "shares only two of the owner's three repositories",
			Workspace:     agentopsv1alpha1.WorkspaceShared,
			Repos:         []string{"repoa", "repob"},
		},
		{
			Name:          "subpath-member",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: domainCap},
			Description:   "shares only one sub-directory of the owner's tree",
			Workspace:     agentopsv1alpha1.WorkspaceShared,
			SubPath:       "repoa",
		},
		{
			Name:          "whole-member",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: domainCap},
			Description:   "shares the owner's whole tree, no selector at all",
			Workspace:     agentopsv1alpha1.WorkspaceShared,
		},
	}
	co := coordinatorObjWithChannels(coordName, ProfileStub, []string{srcName}, []string{ChannelConsole}, entries)
	co.Spec.RuntimeRef = &agentopsv1alpha1.ObjectRef{Name: rtName}
	co.Spec.Repositories = []agentopsv1alpha1.RepositoryEntry{
		{Name: "repoa", URL: urls["repoa"]},
		{Name: "repob", URL: urls["repob"]},
		{Name: "repoc", URL: urls["repoc"]},
	}
	co.Spec.Persistence = &agentopsv1alpha1.PipelinePersistence{
		Workspace: &agentopsv1alpha1.PersistenceBinding{ClaimName: wsClaim},
	}
	mustCreate(t, e.K, co)
	if err := waitCoordinatorReady(ctx, e.K, coordName, 2*time.Minute); err != nil {
		t.Fatal(err)
	}

	fp := "e2e-reposcope-root-" + suffix
	e.PostTask(t, srcName, fp, "read repoa/repoa.txt")
	rootConv := e.ConversationFor(t, fp, 2*time.Minute)
	rootConv = e.WaitRun(t, rootConv.Name, 1, 4*time.Minute)
	want := "[stub] read repoa/repoa.txt content=[repoa marker\n]"
	if run := rootConv.Status.Runs[0]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("the owner's own clone of all three repositories must succeed before any member shares it: %+v", run)
	}
	return coordName, rootConv
}

// TestCoordinatorMemberWithReposSelectorSeesOnlySelectedRepositories is
// per-repo-scoping's core promise, end to end: `agents[].repos` mounts one
// VolumeMount per named repository and nothing else of the owner's tree —
// hard isolation, never a path convention a cooperating agent could step
// around. Exercises kernel.CheckSharedRepos (at invoke, through
// members.go's shareWorkspace/applyWorkspaceSelector) and
// runtimepod/podspec.go's workspaceMounts' own `len(conv.WorkspaceRepos) >
// 0` branch, on a REAL kubelet mounting the SAME claim twice with two
// different VolumeMount sets.
func TestCoordinatorMemberWithReposSelectorSeesOnlySelectedRepositories(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	coordName, root := reposcopingFixture(t, e, "repos-"+stamp)

	member := e.invokeMember(t, coordName, root.Name, "repos-member", "read repoa/repoa.txt")
	memberConv := e.WaitRun(t, member, 1, 3*time.Minute)
	want := "[stub] read repoa/repoa.txt content=[repoa marker\n]"
	if run := memberConv.Status.Runs[0]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("a repos selector must mount the FIRST named repository: %+v", run)
	}

	attached := e.invokeMember(t, coordName, root.Name, "repos-member", "read repob/repob.txt")
	if attached != member {
		t.Fatalf("a second invoke of the same entry must attach to the live member %q, got %q", member, attached)
	}
	memberConv = e.WaitRun(t, member, 2, 3*time.Minute)
	want = "[stub] read repob/repob.txt content=[repob marker\n]"
	if run := memberConv.Status.Runs[1]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("a repos selector must mount the SECOND named repository too: %+v", run)
	}

	e.invokeMember(t, coordName, root.Name, "repos-member", "read repoc/repoc.txt")
	memberConv = e.WaitRun(t, member, 3, 3*time.Minute)
	want = "[stub] read repoc/repoc.txt missing"
	if run := memberConv.Status.Runs[2]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("a repos selector must make every OTHER repository of the owner's tree unreachable, "+
			"never merely hidden by convention: %+v", run)
	}
}

// TestCoordinatorMemberWithSubPathSelectorSeesOnlyThatSubdirectory is
// per-repo-scoping's other shape: `agents[].subPath` mounts a single
// sub-directory of the owner's tree AT `/workspace`, in place of the whole
// tree — never nested one level further down. Exercises
// kernel.CheckSharedSubPath and runtimepod/podspec.go's workspaceMounts'
// `conv.WorkspaceSubPath != ""` branch.
func TestCoordinatorMemberWithSubPathSelectorSeesOnlyThatSubdirectory(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	coordName, root := reposcopingFixture(t, e, "subpath-"+stamp)

	member := e.invokeMember(t, coordName, root.Name, "subpath-member", "read repoa.txt")
	memberConv := e.WaitRun(t, member, 1, 3*time.Minute)
	want := "[stub] read repoa.txt content=[repoa marker\n]"
	if run := memberConv.Status.Runs[0]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("a subPath selector must mount that sub-directory AT /workspace itself: %+v", run)
	}

	e.invokeMember(t, coordName, root.Name, "subpath-member", "read repob.txt")
	memberConv = e.WaitRun(t, member, 2, 3*time.Minute)
	want = "[stub] read repob.txt missing"
	if run := memberConv.Status.Runs[1]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("a subPath selector must make a SIBLING directory of the owner's tree unreachable: %+v", run)
	}

	e.invokeMember(t, coordName, root.Name, "subpath-member", "read repoa/repoa.txt")
	memberConv = e.WaitRun(t, member, 3, 3*time.Minute)
	want = "[stub] read repoa/repoa.txt missing"
	if run := memberConv.Status.Runs[2]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("a subPath selector mounts the sub-directory IN PLACE of the whole tree, "+
			"never nested one level further down: %+v", run)
	}
}

// TestCoordinatorSharedMemberWithNoSelectorStillSeesTheWholeOwnerTree is the
// sanity half of per-repo-scoping (#639 requirement 4): a `workspace:
// shared` entry naming neither `repos` nor `subPath` is unchanged by this
// change — it still mounts the owner's WHOLE tree, every repository of it,
// exactly as member-workspace-sharing already proved for a single-tree
// owner. This is a fresh fact, not a re-test of that one: here the owner
// resolves THREE repositories, the shape workspaceMounts' own default
// branch (`ownerSubPath` unmodified) had never been exercised against on a
// real cluster.
func TestCoordinatorSharedMemberWithNoSelectorStillSeesTheWholeOwnerTree(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	coordName, root := reposcopingFixture(t, e, "whole-"+stamp)

	member := e.invokeMember(t, coordName, root.Name, "whole-member", "read repoa/repoa.txt")
	memberConv := e.WaitRun(t, member, 1, 3*time.Minute)
	want := "[stub] read repoa/repoa.txt content=[repoa marker\n]"
	if run := memberConv.Status.Runs[0]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("workspace: shared with no selector must still mount the owner's own repository, unchanged by this change: %+v", run)
	}

	e.invokeMember(t, coordName, root.Name, "whole-member", "read repoc/repoc.txt")
	memberConv = e.WaitRun(t, member, 2, 3*time.Minute)
	want = "[stub] read repoc/repoc.txt content=[repoc marker\n]"
	if run := memberConv.Status.Runs[1]; run.Status != "succeeded" || run.Result != want {
		t.Fatalf("workspace: shared with no selector must still reach EVERY repository of the owner's tree, not just the first: %+v", run)
	}
}

// TestCoordinatorScopedWorkspaceSelectorsRefuseBadEntriesAtReadinessAndInvoke
// is per-repo-scoping's refusal half (#639 requirement 3): an entry naming a
// `repos` value the owner does not check out, and one whose resolved
// `workingDir` falls outside its own `repos` selection, both refuse —
// NAMING THE ENTRY — at the Coordinator's own `Ready` condition (a real
// controller reconcile against a live API server, coordinators.go's
// scopedWorkspaceProblems/scopedWorkspaceEntryProblems) and again, through
// the LIVE deployed manager's own `/coordinate/invoke` HTTP surface, at
// invoke time (members.go's shareWorkspace/applyWorkspaceSelector/
// applyOwnerWorkingDir, kernel.CheckSharedRepos/CheckSharedWorkingDirAgainstRepos).
//
// Neither bad entry can ever be invoked through a CLAIMED source — this
// Coordinator is Ready=False by construction, so it is never a Ready
// claimant (wiring.md) — so the root is opened by an ADDRESSED chat command
// instead, which is a plain Get by name with no claim or Ready check,
// exactly as coordinator_chat_test.go's own addressed lane already proves
// against this same live manager.
func TestCoordinatorScopedWorkspaceSelectorsRefuseBadEntriesAtReadinessAndInvoke(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())

	domainCap := "e2e-reposcope-bad-domain-" + stamp
	mustCreate(t, e.K, agentCapability(domainCap, ProfileStub))

	workingDirCap := "e2e-reposcope-bad-wd-" + stamp
	wdCapObj := agentCapability(workingDirCap, ProfileStub)
	wdCapObj.Spec.WorkingDir = "docs"
	mustCreate(t, e.K, wdCapObj)

	coordName := "e2e-reposcope-bad-co-" + stamp
	co := coordinatorObj(coordName, ProfileStub, nil, []agentopsv1alpha1.CoordinatorAgentEntry{
		{
			Name:          "bad-repo",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: domainCap},
			Description:   "names a repository its owner never checks out",
			Workspace:     agentopsv1alpha1.WorkspaceShared,
			Repos:         []string{"ghost"},
		},
		{
			Name:          "bad-workingdir",
			CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: workingDirCap},
			Description:   "starts outside the two repositories it is scoped to",
			Workspace:     agentopsv1alpha1.WorkspaceShared,
			Repos:         []string{"app", "infra"},
		},
	})
	// Fake, unreachable URLs: this lane never waits for a successful clone —
	// only the RESOLVED repository LIST (names, not reachability) feeds
	// both the readiness check and the invoke-time one, and both run long
	// before any init container would ever try to fetch one of these.
	co.Spec.Repositories = []agentopsv1alpha1.RepositoryEntry{
		{Name: "app", URL: "http://nowhere.invalid/app.git"},
		{Name: "infra", URL: "http://nowhere.invalid/infra.git"},
		{Name: "docs", URL: "http://nowhere.invalid/docs.git"},
	}
	co.Spec.Persistence = &agentopsv1alpha1.PipelinePersistence{
		Workspace: &agentopsv1alpha1.PersistenceBinding{ClaimName: "e2e-reposcope-bad-ws-" + stamp},
	}
	mustCreate(t, e.K, co)

	// 1. Readiness: a real controller reconcile against a live API server
	// names BOTH bad entries on the Coordinator's own Ready condition — the
	// owner's repository LIST is only known once the capability and
	// profile resolve, which only a reconcile (never the CRD's own CEL)
	// can do.
	waitFor(t, "Ready=False naming both the unknown repos name and the workingDir outside the selection", 2*time.Minute, func() (bool, error) {
		var cur agentopsv1alpha1.Coordinator
		if err := e.K.Get(ctx, types.NamespacedName{Namespace: Namespace, Name: coordName}, &cur); err != nil {
			return false, nil
		}
		for _, c := range cur.Status.Conditions {
			if c.Type != "Ready" {
				continue
			}
			if c.Status != metav1.ConditionFalse {
				return false, fmt.Errorf("unexpectedly Ready: %s: %s", c.Reason, c.Message)
			}
			if strings.Contains(c.Message, "bad-repo") && strings.Contains(c.Message, "ghost") &&
				strings.Contains(c.Message, "bad-workingdir") && strings.Contains(c.Message, "outside the repos selector") {
				return true, nil
			}
			return false, fmt.Errorf("Ready=False but missing an expected entry: %s", c.Message)
		}
		return false, fmt.Errorf("no Ready condition yet")
	})

	// 2. Invoke time: the SAME two refusals, now against the live deployed
	// manager's own /coordinate/invoke.
	start := time.Now().Add(-5 * time.Second)
	task := "e2e-reposcope-bad-" + stamp
	e.PostSignal(t, SourceTelegram, map[string]any{
		"initiationId": "e2e-reposcope-bad-" + stamp, "kind": "chat",
		"payload": "/" + coordName + " " + task,
		"labels":  map[string]string{"agentops.dev/channel": ChannelTelegram, "agentops.dev/sender": "e2e-operator"},
	})
	root := waitForCoordinatorRoot(ctx, t, e, coordName, start, 2*time.Minute)
	token := coordinatorToken(e, coordName, root.Name)

	code, out := e.coordinateCall(t, "/coordinate/invoke", token,
		map[string]any{"conversation": string(root.UID), "agent": "bad-repo", "task": "whatever"})
	if code != 500 {
		t.Fatalf("invoking an entry naming a repository the owner does not check out must be refused, got %d %v", code, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "bad-repo") || !strings.Contains(msg, "ghost") {
		t.Fatalf("the refusal must name the entry and the unknown repository, got %v", out)
	}

	code, out = e.coordinateCall(t, "/coordinate/invoke", token,
		map[string]any{"conversation": string(root.UID), "agent": "bad-workingdir", "task": "whatever"})
	if code != 500 {
		t.Fatalf("invoking an entry whose workingDir falls outside its own repos selection must be refused, got %d %v", code, out)
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "bad-workingdir") || !strings.Contains(msg, "outside the repos selector") {
		t.Fatalf("the refusal must name the entry and the workingDir-outside-selector rule, got %v", out)
	}
}
