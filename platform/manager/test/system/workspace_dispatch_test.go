//go:build system

package system

// This file closes the SYSTEM tier's own gap on multi-repo-workspace's
// dispatch-side code (internal/dispatch/workspace.go, internal/dispatch/
// dispatch.go's AgentFile branch, internal/runtimes/handler/runtimepod/workspacesync.go,
// internal/runtimes/handler/runtimepod/podspec.go's START_DIR) — through a REAL pod, a REAL
// init-container clone and the stub runtime's own `wiring` directive, which
// echoes back the exact wire values a real agent's work unit carried
// (agentFile, workspace, startDir): see test/stubruntime's own `wiring`
// directive comment for why this is the one directive built for exactly
// this.
//
// What this file does NOT attempt: internal/dispatch/workspace.go's
// `resolvePromptPath`/`splitPromptQualifier` compute a PromptFile value the
// stub runtime never reads or echoes back (it only ever consumes
// PromptVars["USER_TASK"], regardless of whether PromptFile or PromptText
// carried the prompt) — so a profile's `prompt`/`replyPrompt` qualifier has
// no independently observable outcome through this harness. The tests below
// still SET Prompt alongside AgentFile on two of the scenarios, which
// exercises every line of resolvePromptPath/splitPromptQualifier/repoNamed
// that a Ready pipeline can reach (see the per-test comments for exactly
// which), while the asserted outcome is the agentFile/workingDir wiring the
// stub DOES echo — the qualifier parsing's own string-for-string correctness
// stays pinned at the unit tier (internal/dispatch/workspace_test.go).

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// workspaceProfileCustom is workspaceProfile's own variant for a scenario
// needing AgentFile/WorkingDir/Prompt — fields the shared helper never
// sets, since it always sets Agent (mutually exclusive with AgentFile by
// the profile's own CEL rule). mutate configures the profile before it is
// created; everything else (the dedicated SignalSource, the console-bound
// Pipeline, waiting for Ready) is identical to workspaceProfile.
func workspaceProfileCustom(ctx context.Context, t *testing.T, e *Env, name string,
	repos []agentopsv1alpha1.RepositoryEntry, mutate func(*agentopsv1alpha1.AgentProfile)) *agentopsv1alpha1.Pipeline {
	t.Helper()
	profile := &agentopsv1alpha1.AgentProfile{ObjectMeta: metav1.ObjectMeta{Name: name}}
	profile.Spec.OutputFormat = agentopsv1alpha1.OutputFormat("none")
	profile.Spec.SystemPrompt = "You are the e2e stub."
	profile.Spec.Repositories = repos
	if mutate != nil {
		mutate(profile)
	}
	mustCreate(t, e.K, profile)
	mustCreate(t, e.K, source(name, "e2e", nil))
	p := pipeline(name, name, []string{name}, []string{ChannelConsole})
	mustCreate(t, e.K, p)
	if err := waitPipelineReady(ctx, e.K, name, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	return p
}

// wiringResult runs the `wiring` directive as the conversation's first unit
// and returns the stub's echoed result line.
func wiringResult(t *testing.T, e *Env, srcName, fp string) string {
	t.Helper()
	e.PostTask(t, srcName, fp, "wiring")
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	conv = e.WaitRun(t, conv.Name, 1, 4*time.Minute)
	run := conv.Status.Runs[0]
	if run.Status != "succeeded" {
		t.Fatalf("the wiring run did not succeed: %+v", run)
	}
	return run.Result
}

// TestWorkspaceAgentFileWithRepoAndWorkingDirResolveThroughARealPod pins,
// against a real two-repository clone:
//
//   - dispatch.go's `if c.AgentFile != nil` branch (AgentFile rides beside
//     Agent) and workspace.go's workspacePath TRUE branch (two or more
//     repositories, a non-empty repo) — agentFile.repo names "beta".
//   - runtimepod/podspec.go's START_DIR branch — workingDir names "alpha".
//   - runtimepod/workspacesync.go's WORKSPACE_AGENT_FILE env (the resolved,
//     non-nil branch of workspaceAgentFileJSON).
//   - workspace.go's splitPromptQualifier/repoNamed MATCH path and
//     resolvePromptPath's repo-already-set path (74,75,78) — profile.Prompt
//     carries a `beta:` qualifier that resolves, exercising the same
//     functions the Ready condition's own prompt check already proved
//     clean on this exact profile.
func TestWorkspaceAgentFileWithRepoAndWorkingDirResolveThroughARealPod(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-afwd-" + stamp

	urls := startGitFixture(ctx, t, e, "alpha", "beta")
	workspaceProfileCustom(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "alpha", URL: urls["alpha"]},
		{Name: "beta", URL: urls["beta"]},
	}, func(p *agentopsv1alpha1.AgentProfile) {
		// beta.txt is the marker file buildBareRepo commits into every
		// fixture repo (see startGitFixture) — the one file workspace-sync's
		// own existence check (platform/workspace-sync/agentfile.go) can
		// verify without baking bespoke content into the git fixture.
		p.Spec.AgentFile = &agentopsv1alpha1.AgentFileRef{Repo: "beta", Path: "beta.txt"}
		p.Spec.WorkingDir = "alpha"
		p.Spec.Prompt = "beta:prompts/task.md"
	})

	result := wiringResult(t, e, name, "e2e-ws-afwd-run-"+stamp)
	if want := "agentFile=[/workspace/beta/beta.txt]"; !strings.Contains(result, want) {
		t.Fatalf("agentFile must resolve to beta's subdirectory: %q (want %q)", result, want)
	}
	if want := "startDir=[/workspace/alpha]"; !strings.Contains(result, want) {
		t.Fatalf("START_DIR must resolve to alpha's subdirectory: %q (want %q)", result, want)
	}
	if want := "workspace=[/workspace]"; !strings.Contains(result, want) {
		t.Fatalf("WORKSPACE must stay the fixed mount point: %q (want %q)", result, want)
	}
}

// TestWorkspaceOneRepositoryAgentFileAndUnqualifiedPromptFallBackToRoot pins
// the one-repository complement of the test above:
//
//   - workspace.go's workspacePath FALSE branch (fewer than two
//     repositories) — agentFile.repo is correctly left empty, since a
//     sole repository needs no disambiguation.
//   - workspace.go's splitPromptQualifier NO-QUALIFIER path (line 58
//     reached directly, with no colon in the raw prompt at all) and
//     resolvePromptPath's own agentFile-fallback assignment (line 76:
//     `repo == "" && agentFile != nil`) — profile.Prompt carries no `:`
//     qualifier while AgentFile is set.
//   - no workingDir: START_DIR is absent, so the stub's own startDirectory()
//     falls back to WORKSPACE, which the existing one-repository tests
//     already pin — not re-asserted here beyond "still /workspace".
func TestWorkspaceOneRepositoryAgentFileAndUnqualifiedPromptFallBackToRoot(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-afsolo-" + stamp

	urls := startGitFixture(ctx, t, e, "solo")
	workspaceProfileCustom(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "solo", URL: urls["solo"]},
	}, func(p *agentopsv1alpha1.AgentProfile) {
		// solo.txt is the same per-repo marker file used above — the sole
		// file workspace-sync's existence check can verify.
		p.Spec.AgentFile = &agentopsv1alpha1.AgentFileRef{Path: "solo.txt"}
		p.Spec.Prompt = "prompts/followup.md"
	})

	result := wiringResult(t, e, name, "e2e-ws-afsolo-run-"+stamp)
	if want := "agentFile=[/workspace/solo.txt]"; !strings.Contains(result, want) {
		t.Fatalf("a sole repository's agentFile must resolve directly under /workspace, no repo qualifier needed: %q (want %q)", result, want)
	}
	if want := "workspace=[/workspace]"; !strings.Contains(result, want) {
		t.Fatalf("WORKSPACE must stay the fixed mount point: %q (want %q)", result, want)
	}
}

// containerHasEnvFromSecretKey is containerHasEnvFromSecret (workspace_test.go)
// with the Secret KEY also checked — needed to tell an `https` credential's
// `token` key apart from an `ssh` credential's `sshKey` key, both sourced
// from the same env var name in different scenarios.
func containerHasEnvFromSecretKey(c corev1.Container, envName, secretName, key string) bool {
	for _, ev := range c.Env {
		if ev.Name != envName {
			continue
		}
		return ev.ValueFrom != nil && ev.ValueFrom.SecretKeyRef != nil &&
			ev.ValueFrom.SecretKeyRef.Name == secretName && ev.ValueFrom.SecretKeyRef.Key == key
	}
	return false
}

// TestWorkspaceSSHCredentialReachesInitContainerAsSSHKey mirrors
// TestWorkspaceAgentContainerNeverHoldsARepositoryCredential's own placement
// proof, with an `ssh` auth type instead of `https` — pinning
// workspaceRepoCredSecretKey's OTHER branch (runtimepod/workspacesync.go):
// `ssh` maps to the Secret key `sshKey`, not `token`. The fixture's git
// server is plain, unauthenticated HTTP, which never invokes
// GIT_SSH_COMMAND regardless of this credential — platform/workspace-sync's
// own gitEnvFor only ever uses it for an actual ssh:// transport — so the
// clone succeeds exactly as the https-credentialed one does, and this lane
// again proves the credential's PLACEMENT, never that anything enforced it.
func TestWorkspaceSSHCredentialReachesInitContainerAsSSHKey(t *testing.T) {
	e := requireEnv(t)
	ctx := context.Background()
	stamp := fmt.Sprint(time.Now().UnixNano())
	name := "e2e-ws-sshcred-" + stamp
	secretName := "e2e-ws-sshcred-secret-" + stamp

	urls := startGitFixture(ctx, t, e, "alpha", "beta")
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretName},
		StringData: map[string]string{"sshKey": "not-a-real-key-not-a-secret\n"}}
	mustCreateIn(t, e.K, ConversationsNamespace, secret)
	workspaceProfile(ctx, t, e, name, []agentopsv1alpha1.RepositoryEntry{
		{Name: "alpha", URL: urls["alpha"]},
		// beta is this list's SECOND entry (zero-based index 1, design D5),
		// so its credential must reach the pod as REPO_CRED_1.
		{Name: "beta", URL: urls["beta"], Auth: &agentopsv1alpha1.RepoAuth{
			Type: agentopsv1alpha1.RepoAuthSSH, SecretRef: agentopsv1alpha1.ObjectRef{Name: secretName},
		}},
	})

	conv, first := firstReadResult(t, e, name, "e2e-ws-sshcred-run-"+stamp, "beta/beta.txt")
	if first != "[stub] read beta/beta.txt content=[beta marker\n]" {
		t.Fatalf("beta must still clone over the fixture's plain HTTP transport: %q", first)
	}

	pod := runtimePodFor(t, ctx, e, conv)
	init, ok := findPodContainer(pod, workspaceSyncInitContainerName)
	if !ok {
		t.Fatalf("the pod must carry a %s init container: %+v", workspaceSyncInitContainerName, pod.Spec.InitContainers)
	}
	if !containerHasEnvFromSecretKey(init, "REPO_CRED_1", secretName, "sshKey") {
		t.Fatalf("an ssh-typed credential must reach the init container as REPO_CRED_1 keyed on sshKey, from %s: %+v", secretName, init.Env)
	}
}
