// multi-repo-workspace, task 4.1/4.2: Build reads the Conversation's OWN
// snapshotted repository list, never the live AgentProfile — an edit to the
// profile after creation must change nothing a rebuilt pod does (design D2).
// Cloning itself happens in the workspace-sync init container, never in the
// agent container, so these tests pin the boundary: WORKSPACE_REPOS and any
// credential live on the init container alone, and the agent container
// carries no REPO_*/GIT_* variable and no credential at all.
package runtimepod

import (
	"encoding/json"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/mcpcompile"
)

// envVar finds the worker container's env var by name, "" when absent.
func envVar(pod *corev1.Pod, name string) string {
	return envOf(&pod.Spec.Containers[0], name)
}

// envVarSet reports whether the worker container carries an env var by this
// name at all — distinct from envVar's "" for an empty-valued one.
func envVarSet(pod *corev1.Pod, name string) bool {
	for _, e := range pod.Spec.Containers[0].Env {
		if e.Name == name {
			return true
		}
	}
	return false
}

// buildWithSnapshot is the test fixture's own Build call: a conversation
// carrying a snapshot, a profile that may disagree with it, and an image for
// the init container so its absence is never what a test is really pinning.
func buildWithSnapshot(conv *state.ConversationRecord, profile *agentopsv1alpha1.AgentProfile) *corev1.Pod {
	return Build(conv, profile, mcpcompile.Result{}, "mcp-cm",
		Resolved{Config: Config{Image: "img", WorkspaceSyncImage: "workspace-sync:1"}}, "master-key")
}

// forbiddenAgentEnv is every variable name this change retires from the
// agent container: the deprecated single-repository shape plus the
// credential-only vars workspace-sync reads instead (design D4/D5/D9).
var forbiddenAgentEnv = []string{"REPO_URL", "REPO_REF", "GIT_AUTH_TYPE", "GIT_SSH_KEY", "GIT_TOKEN"}

// TestAgentContainerCarriesNoRepositoryVariable is task 4.1's own pod-spec
// test: no git credential and no REPO_*/GIT_* variable anywhere on the
// agent container's env list, however many repositories (and however many
// of them are credentialed) the conversation resolved.
func TestAgentContainerCarriesNoRepositoryVariable(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "conv-a", ID: "id-a",
		Repositories: []state.RepositoryEntry{
			{Name: "app", URL: "https://example.com/app.git", Ref: "release-1",
				Auth: &state.RepoAuth{Type: "https", SecretRef: "app-token"}},
			{Name: "infra", URL: "git@example.com:team/infra.git", Ref: "main",
				Auth: &state.RepoAuth{Type: "ssh", SecretRef: "infra-key"}},
		},
	}
	pod := buildWithSnapshot(conv, &agentopsv1alpha1.AgentProfile{})
	worker := pod.Spec.Containers[0]

	for _, name := range forbiddenAgentEnv {
		for _, e := range worker.Env {
			if e.Name == name {
				t.Errorf("agent container carries %q, which must never reach it", name)
			}
			if strings.HasPrefix(e.Name, "REPO_CRED_") {
				t.Errorf("agent container carries a credential var %q", e.Name)
			}
		}
	}
	if worker.Name != "worker" {
		t.Fatalf("worker container name = %q", worker.Name)
	}
}

// TestInitContainerCarriesExactlyTheExpectedCredentials proves the other
// half: the init container gets WORKSPACE_REPOS and one REPO_CRED_<n> per
// credentialed repository, keyed by POSITION in the full list — including a
// repository with none between two that have one, so the index is never
// just a count of credentialed entries.
func TestInitContainerCarriesExactlyTheExpectedCredentials(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "conv-b", ID: "id-b",
		Repositories: []state.RepositoryEntry{
			{Name: "app", URL: "https://example.com/app.git",
				Auth: &state.RepoAuth{Type: "https", SecretRef: "app-token"}},
			{Name: "docs", URL: "https://example.com/docs.git"}, // no auth
			{Name: "infra", URL: "git@example.com:team/infra.git",
				Auth: &state.RepoAuth{Type: "ssh", SecretRef: "infra-key"}},
		},
	}
	pod := buildWithSnapshot(conv, &agentopsv1alpha1.AgentProfile{})

	init := container(pod, workspaceSyncContainerName)
	if init == nil {
		t.Fatal("expected a workspace-sync init container")
	}
	if init.Image != "workspace-sync:1" {
		t.Fatalf("init image = %q, want the configured workspace-sync image", init.Image)
	}

	creds := map[string]*corev1.EnvVarSource{}
	for _, e := range init.Env {
		if strings.HasPrefix(e.Name, "REPO_CRED_") {
			creds[e.Name] = e.ValueFrom
		}
	}
	if len(creds) != 2 {
		t.Fatalf("got %d credential vars, want exactly 2: %+v", len(creds), creds)
	}
	app, ok := creds["REPO_CRED_0"]
	if !ok || app.SecretKeyRef == nil || app.SecretKeyRef.Name != "app-token" || app.SecretKeyRef.Key != "token" {
		t.Fatalf("REPO_CRED_0 = %+v, want app-token/token", app)
	}
	if _, ok := creds["REPO_CRED_1"]; ok {
		t.Fatal("REPO_CRED_1 names the uncredentialed middle entry (docs) and must not appear")
	}
	infra, ok := creds["REPO_CRED_2"]
	if !ok || infra.SecretKeyRef == nil || infra.SecretKeyRef.Name != "infra-key" || infra.SecretKeyRef.Key != "sshKey" {
		t.Fatalf("REPO_CRED_2 = %+v, want infra-key/sshKey", infra)
	}

	var repos []map[string]any
	if err := json.Unmarshal([]byte(envOf(init, "WORKSPACE_REPOS")), &repos); err != nil {
		t.Fatalf("WORKSPACE_REPOS is not valid JSON: %v", err)
	}
	if len(repos) != 3 {
		t.Fatalf("WORKSPACE_REPOS has %d entries, want 3", len(repos))
	}
	if repos[0]["name"] != "app" || repos[2]["name"] != "infra" {
		t.Fatalf("WORKSPACE_REPOS order/content wrong: %+v", repos)
	}
}

// TestNoRepositoriesAddsNoInitContainer is the spec's own "no list, no init
// container" scenario.
func TestNoRepositoriesAddsNoInitContainer(t *testing.T) {
	conv := &state.ConversationRecord{Name: "conv-c", ID: "id-c"}
	pod := buildWithSnapshot(conv, &agentopsv1alpha1.AgentProfile{Spec: agentopsv1alpha1.AgentProfileSpec{
		Repository: &agentopsv1alpha1.RepositorySpec{URL: "https://example.com/not-mine.git"},
	}})

	if container(pod, workspaceSyncContainerName) != nil {
		t.Fatal("no init container should be added for a conversation that resolved no repositories")
	}
	if got := envVar(pod, "WORKSPACE"); got != workspaceMountPath {
		t.Fatalf("WORKSPACE = %q, want %q even with zero repositories", got, workspaceMountPath)
	}
	if envVarSet(pod, "START_DIR") {
		t.Fatal("no workingDir was resolved, so START_DIR must be absent")
	}
}

// TestBuildIgnoresASecondRepositoryEditedInAfterCreation is "a later edit
// does not re-wire a running conversation" (multi-repo-workspace), proven at
// the pod-builder boundary: a profile that grew a SECOND, different
// repository after this conversation's own single-entry snapshot was
// written must still only ever see the one it was created with.
func TestBuildIgnoresASecondRepositoryEditedInAfterCreation(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "conv-d", ID: "id-d",
		Repositories: []state.RepositoryEntry{{Name: "app", URL: "https://example.com/app.git", Ref: "main"}},
	}
	editedProfile := &agentopsv1alpha1.AgentProfile{}
	editedProfile.Spec.Repositories = []agentopsv1alpha1.RepositoryEntry{
		{Name: "app", URL: "https://example.com/app.git", Ref: "main"},
		{Name: "infra", URL: "https://example.com/infra.git", Ref: "main"},
	}

	pod := buildWithSnapshot(conv, editedProfile)

	var repos []map[string]any
	if err := json.Unmarshal([]byte(envOf(container(pod, workspaceSyncContainerName), "WORKSPACE_REPOS")), &repos); err != nil {
		t.Fatalf("WORKSPACE_REPOS is not valid JSON: %v", err)
	}
	if len(repos) != 1 || repos[0]["name"] != "app" {
		t.Fatalf("WORKSPACE_REPOS = %+v, want the conversation's own frozen one-entry snapshot", repos)
	}
}

// TestStartDirFollowsTheSnapshottedWorkingDir is task 4.2's own test: START_DIR
// is present, under /workspace, exactly when the snapshot resolved a
// workingDir — absent otherwise.
func TestStartDirFollowsTheSnapshottedWorkingDir(t *testing.T) {
	withDir := &state.ConversationRecord{Name: "conv-e", ID: "id-e", WorkingDir: "infra"}
	podWithDir := buildWithSnapshot(withDir, &agentopsv1alpha1.AgentProfile{})
	if got := envVar(podWithDir, "START_DIR"); got != "/workspace/infra" {
		t.Fatalf("START_DIR = %q, want /workspace/infra", got)
	}

	withoutDir := &state.ConversationRecord{Name: "conv-f", ID: "id-f"}
	podWithoutDir := buildWithSnapshot(withoutDir, &agentopsv1alpha1.AgentProfile{})
	if envVarSet(podWithoutDir, "START_DIR") {
		t.Fatal("no workingDir was resolved, so START_DIR must be absent")
	}
}
