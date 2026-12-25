//go:build system

package system

// Section 8's own gap at the SYSTEM tier for this PR's workspace-layout
// validation (internal/controller/workspace_validate.go): every branch
// below is already pinned at the unit and envtest tiers
// (internal/integration/multirepoworkspace_ready_test.go runs the exact
// same scenarios against envtest's real API server). Coverage is measured
// PER TIER, from only the tests carrying that tier's build tag, so the same
// behaviour needs its own system-tagged exercise to count here — this file
// is that exercise, against the REAL cluster's manager, its REAL informers
// and its REAL reconcile loop, not a fake client.
//
// None of these need a pod, a git fixture or a signal: workspaceLayoutProblem
// runs on every Pipeline/Coordinator reconcile, driven purely by the CR's
// own spec, so the Ready condition it writes is the one live fact to check.

import (
	"context"
	"fmt"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	runtimesdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
)

// wsvRepos is a two-entry repositories[] list, real-looking but never
// cloned — Ready validation reads only the spec, so an unreachable URL
// proves nothing less than a reachable one would.
func wsvRepos() []agentopsv1alpha1.RepositoryEntry {
	return []agentopsv1alpha1.RepositoryEntry{
		{Name: "app", URL: "https://example.invalid/app.git"},
		{Name: "infra", URL: "https://example.invalid/infra.git"},
	}
}

// wsvProfile creates a minimal AgentProfile a workspace-validation test's
// Pipeline/Coordinator can reference by ProfileRef — never itself carrying
// a repository, so the resolved list in every case below comes from the
// HOLDER's own inline fields, exactly as ResolveRepositories prefers.
func wsvProfile(t *testing.T, e *Env, name string) {
	t.Helper()
	p := &agentopsv1alpha1.AgentProfile{ObjectMeta: metav1.ObjectMeta{Name: name}}
	p.Spec.Agent = "stub"
	p.Spec.OutputFormat = agentopsv1alpha1.OutputFormatNone
	p.Spec.SystemPrompt = "You are the e2e workspace-validate stub."
	mustCreate(t, e.K, p)
}

// waitPipelineReadyCondition polls until name's Pipeline carries ANY Ready
// condition (true or false) and returns it — unlike waitPipelineReady,
// which only succeeds on True, a workspace-layout test needs the FALSE
// case's own Reason.
func waitPipelineReadyCondition(t *testing.T, e *Env, name string, timeout time.Duration) metav1.Condition {
	t.Helper()
	ctx := context.Background()
	var found metav1.Condition
	waitFor(t, "a Ready condition on pipeline "+name, timeout, func() (bool, error) {
		var p agentopsv1alpha1.Pipeline
		if err := e.K.Get(ctx, types.NamespacedName{Namespace: e.K.Namespace, Name: name}, &p); err != nil {
			return false, err
		}
		for _, c := range p.Status.Conditions {
			if c.Type == "Ready" {
				found = c
				return true, nil
			}
		}
		return false, nil
	})
	return found
}

// waitCoordinatorReadyCondition is waitPipelineReadyCondition's own twin for
// Coordinator — the other holder workspaceLayoutProblem validates.
func waitCoordinatorReadyCondition(t *testing.T, e *Env, name string, timeout time.Duration) metav1.Condition {
	t.Helper()
	ctx := context.Background()
	var found metav1.Condition
	waitFor(t, "a Ready condition on coordinator "+name, timeout, func() (bool, error) {
		var co agentopsv1alpha1.Coordinator
		if err := e.K.Get(ctx, types.NamespacedName{Namespace: e.K.Namespace, Name: name}, &co); err != nil {
			return false, err
		}
		for _, c := range co.Status.Conditions {
			if c.Type == "Ready" {
				found = c
				return true, nil
			}
		}
		return false, nil
	})
	return found
}

func assertReadyFalse(t *testing.T, cond metav1.Condition, wantReason string) {
	t.Helper()
	if cond.Status != metav1.ConditionFalse || cond.Reason != wantReason {
		t.Fatalf("got status=%s reason=%s message=%q, want False/%s", cond.Status, cond.Reason, cond.Message, wantReason)
	}
}

// TestWorkspacePipelineAgentFileRequiresRepoWithTwoRepositories pins
// ReasonAgentFileRepoRequired: two or more repositories resolve, but
// agentFile carries no repo to disambiguate with.
func TestWorkspacePipelineAgentFileRequiresRepoWithTwoRepositories(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	profileName := "e2e-wsv-prof-req-" + stamp
	wsvProfile(t, e, profileName)

	p := &agentopsv1alpha1.Pipeline{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-req-" + stamp}}
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profileName}
	p.Spec.Repositories = wsvRepos()
	p.Spec.AgentFile = &agentopsv1alpha1.AgentFileRef{Path: "agents/x.md"}
	mustCreate(t, e.K, p)

	cond := waitPipelineReadyCondition(t, e, p.Name, 2*time.Minute)
	assertReadyFalse(t, cond, runtimesdomain.ReasonAgentFileRepoRequired)
}

// TestWorkspacePipelineAgentFileRepoUnresolved pins ReasonAgentFileRepoUnresolved:
// agentFile.repo names a repository outside the resolved list.
func TestWorkspacePipelineAgentFileRepoUnresolved(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	profileName := "e2e-wsv-prof-afu-" + stamp
	wsvProfile(t, e, profileName)

	p := &agentopsv1alpha1.Pipeline{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-afu-" + stamp}}
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profileName}
	p.Spec.Repositories = wsvRepos()
	p.Spec.AgentFile = &agentopsv1alpha1.AgentFileRef{Repo: "ghost", Path: "agents/x.md"}
	mustCreate(t, e.K, p)

	cond := waitPipelineReadyCondition(t, e, p.Name, 2*time.Minute)
	assertReadyFalse(t, cond, runtimesdomain.ReasonAgentFileRepoUnresolved)
}

// TestWorkspacePipelineWorkingDirNeedsRepositories pins
// ReasonWorkingDirNeedsRepositories: workingDir set against a single
// resolved repository.
func TestWorkspacePipelineWorkingDirNeedsRepositories(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	profileName := "e2e-wsv-prof-wdc-" + stamp
	wsvProfile(t, e, profileName)

	p := &agentopsv1alpha1.Pipeline{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-wdc-" + stamp}}
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profileName}
	p.Spec.Repositories = []agentopsv1alpha1.RepositoryEntry{{Name: "app", URL: "https://example.invalid/app.git"}}
	p.Spec.WorkingDir = "app"
	mustCreate(t, e.K, p)

	cond := waitPipelineReadyCondition(t, e, p.Name, 2*time.Minute)
	assertReadyFalse(t, cond, runtimesdomain.ReasonWorkingDirNeedsRepositories)
}

// TestWorkspacePipelineWorkingDirUnresolved pins ReasonWorkingDirUnresolved:
// two repositories resolve, but workingDir names a third.
func TestWorkspacePipelineWorkingDirUnresolved(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	profileName := "e2e-wsv-prof-wdu-" + stamp
	wsvProfile(t, e, profileName)

	p := &agentopsv1alpha1.Pipeline{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-wdu-" + stamp}}
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profileName}
	p.Spec.Repositories = wsvRepos()
	p.Spec.WorkingDir = "ghost"
	mustCreate(t, e.K, p)

	cond := waitPipelineReadyCondition(t, e, p.Name, 2*time.Minute)
	assertReadyFalse(t, cond, runtimesdomain.ReasonWorkingDirUnresolved)
}

// TestWorkspacePipelinePromptQualifierUnresolved pins the prompt half of
// ReasonAgentFileRepoUnresolved: a `<repo>:<path>` qualifier on the
// profile's own `prompt` names a repository outside the Pipeline's
// resolved list. Prompt lives only on AgentProfile, so the profile supplies
// it while the Pipeline's own inline repositories win the resolved list.
func TestWorkspacePipelinePromptQualifierUnresolved(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	profileName := "e2e-wsv-prof-pq-" + stamp
	profile := &agentopsv1alpha1.AgentProfile{ObjectMeta: metav1.ObjectMeta{Name: profileName}}
	profile.Spec.OutputFormat = agentopsv1alpha1.OutputFormatNone
	profile.Spec.Prompt = "ghost:prompts/review.md"
	mustCreate(t, e.K, profile)

	p := &agentopsv1alpha1.Pipeline{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-pq-" + stamp}}
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profileName}
	p.Spec.Repositories = wsvRepos()
	mustCreate(t, e.K, p)

	cond := waitPipelineReadyCondition(t, e, p.Name, 2*time.Minute)
	assertReadyFalse(t, cond, runtimesdomain.ReasonAgentFileRepoUnresolved)
}

// TestWorkspacePipelineReplyPromptQualifierUnresolved is the previous test's
// own twin for `replyPrompt` — reached only when `prompt` itself raises no
// problem first (workspaceLayoutProblem checks prompt before replyPrompt),
// so this profile's `prompt` is left unset entirely.
func TestWorkspacePipelineReplyPromptQualifierUnresolved(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	profileName := "e2e-wsv-prof-rpq-" + stamp
	profile := &agentopsv1alpha1.AgentProfile{ObjectMeta: metav1.ObjectMeta{Name: profileName}}
	profile.Spec.OutputFormat = agentopsv1alpha1.OutputFormatNone
	profile.Spec.ReplyPrompt = "ghost:prompts/followup.md"
	mustCreate(t, e.K, profile)

	p := &agentopsv1alpha1.Pipeline{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-rpq-" + stamp}}
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profileName}
	p.Spec.Repositories = wsvRepos()
	mustCreate(t, e.K, p)

	cond := waitPipelineReadyCondition(t, e, p.Name, 2*time.Minute)
	assertReadyFalse(t, cond, runtimesdomain.ReasonAgentFileRepoUnresolved)
}

// TestWorkspaceCoordinatorAgentFileRepoUnresolved pins the SAME
// workspaceLayoutProblem call made from the Coordinator reconciler
// (internal/controller/coordinator_controller.go), a different call site
// than the Pipeline tests above exercise — a Coordinator's own inline
// capability going through dispatch.ResolveCapability rather than
// pipeline_controller.go's manual AgentRef-or-inline branch.
func TestWorkspaceCoordinatorAgentFileRepoUnresolved(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	profileName := "e2e-wsv-prof-co-" + stamp
	wsvProfile(t, e, profileName)

	co := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-co-" + stamp}}
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profileName}
	co.Spec.Repositories = wsvRepos()
	co.Spec.AgentFile = &agentopsv1alpha1.AgentFileRef{Repo: "ghost", Path: "agents/x.md"}
	mustCreate(t, e.K, co)

	cond := waitCoordinatorReadyCondition(t, e, co.Name, 2*time.Minute)
	assertReadyFalse(t, cond, runtimesdomain.ReasonAgentFileRepoUnresolved)
}

// TestWorkspaceCapabilityRefWithNoProfileStillGoesReady pins promptsOf's
// own "no profile named at all" branch (workspace_validate.go's
// capability.ProfileName() == ""): an AgentCapability holding only
// Repositories, referenced by a Pipeline's capabilityRef, with NO
// profileRef of its own anywhere. Nothing here is a profile-wiring defect —
// AgentCapabilitySpec.ProfileRef is documented optional — so the correct,
// live outcome is Ready=True: a prompt/replyPrompt qualifier can raise no
// problem when there is no profile to read either field from.
func TestWorkspaceCapabilityRefWithNoProfileStillGoesReady(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())

	capability := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-cap-noprof-" + stamp}}
	capability.Spec.Repositories = []agentopsv1alpha1.RepositoryEntry{{Name: "solo", URL: "https://example.invalid/solo.git"}}
	mustCreate(t, e.K, capability)

	p := &agentopsv1alpha1.Pipeline{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-capref-noprof-" + stamp}}
	p.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: capability.Name}
	mustCreate(t, e.K, p)

	cond := waitPipelineReadyCondition(t, e, p.Name, 2*time.Minute)
	if cond.Status != metav1.ConditionTrue || cond.Reason != "WiringValid" {
		t.Fatalf("a profile-less capability's repositories must still validate cleanly: status=%s reason=%s message=%q",
			cond.Status, cond.Reason, cond.Message)
	}
}

// TestWorkspaceCapabilityRefWithDanglingProfileStillGoesReady pins
// promptsOf's OTHER early return: a profileRef that names nothing. A
// Pipeline's own capabilityRef branch (pipeline_controller.go) never calls
// wiring/handler.MissingCapabilityRefs on the capability it fetches — that function
// runs only for an INLINE capability reached through a Pipeline's own
// profileRef — so a dangling profileRef living on the REFERENCED
// AgentCapability is never named under "MissingReferences" the way a
// directly-inlined one would be, and reaches workspaceLayoutProblem's
// promptsOf with a profile Get that fails. The live outcome is still
// Ready=True: an unreadable profile answers "no prompt, no replyPrompt",
// which raises no qualifier problem of its own.
func TestWorkspaceCapabilityRefWithDanglingProfileStillGoesReady(t *testing.T) {
	e := requireEnv(t)
	stamp := fmt.Sprint(time.Now().UnixNano())

	capability := &agentopsv1alpha1.AgentCapability{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-cap-ghost-" + stamp}}
	capability.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: "e2e-wsv-ghost-profile-" + stamp}
	capability.Spec.Repositories = []agentopsv1alpha1.RepositoryEntry{{Name: "solo", URL: "https://example.invalid/solo.git"}}
	mustCreate(t, e.K, capability)

	p := &agentopsv1alpha1.Pipeline{ObjectMeta: metav1.ObjectMeta{Name: "e2e-wsv-capref-ghost-" + stamp}}
	p.Spec.AgentRef = &agentopsv1alpha1.ObjectRef{Name: capability.Name}
	mustCreate(t, e.K, p)

	cond := waitPipelineReadyCondition(t, e, p.Name, 2*time.Minute)
	if cond.Status != metav1.ConditionTrue || cond.Reason != "WiringValid" {
		t.Fatalf("a capabilityRef's own dangling profileRef must not be read as a workspace-layout problem: status=%s reason=%s message=%q",
			cond.Status, cond.Reason, cond.Message)
	}
}
