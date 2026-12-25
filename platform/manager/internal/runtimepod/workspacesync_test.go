// Direct, function-level tests of workspacesync.go's own small encoders and
// the auth-type lookup they depend on -- buildWithSnapshot's pod-level tests
// in multirepoworkspace_test.go already pin the boundary (what the AGENT
// container never carries); these pin the EMPTY/unknown/absent branches each
// encoder takes on its own.
package runtimepod

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// workspaceReposJSON answers "" for no repositories, matching
// workspace-sync's own parseRepos treating a blank env var as none.
func TestWorkspaceReposJSONEmptyListIsBlank(t *testing.T) {
	if got := workspaceReposJSON(nil); got != "" {
		t.Fatalf("got %q, want empty string for no repositories", got)
	}
	if got := workspaceReposJSON([]state.RepositoryEntry{}); got != "" {
		t.Fatalf("got %q, want empty string for an empty (non-nil) list", got)
	}
}

// workspaceAgentFileJSON: nil answers "", a resolved ref marshals as the
// wire shape workspace-sync's own AgentFileRef reads.
func TestWorkspaceAgentFileJSON(t *testing.T) {
	if got := workspaceAgentFileJSON(nil); got != "" {
		t.Fatalf("got %q, want empty string for no agent file", got)
	}
	got := workspaceAgentFileJSON(&state.AgentFileRef{Repo: "infra", Path: "agents/ops.md"})
	want := `{"repo":"infra","path":"agents/ops.md"}`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// workspaceRepoCredSecretKey answers the empty string for anything other
// than the two known auth types -- an unrecognized type carries no Secret
// key to read, rather than guessing one.
func TestWorkspaceRepoCredSecretKeyUnknownTypeIsBlank(t *testing.T) {
	if got := workspaceRepoCredSecretKey(string(agentopsv1alpha1.RepoAuthSSH)); got != "sshKey" {
		t.Fatalf("ssh: got %q", got)
	}
	if got := workspaceRepoCredSecretKey(string(agentopsv1alpha1.RepoAuthHTTPS)); got != "token" {
		t.Fatalf("https: got %q", got)
	}
	if got := workspaceRepoCredSecretKey("carrier-pigeon"); got != "" {
		t.Fatalf("got %q, want empty string for an unrecognized auth type", got)
	}
	if got := workspaceRepoCredSecretKey(""); got != "" {
		t.Fatalf("got %q, want empty string for no auth type at all", got)
	}
}

// workspaceRepoCredEnv skips a repository whose auth type resolves to no
// Secret key at all -- an unrecognized type with a SecretRef set must not
// mint a REPO_CRED_<n> var pointing nowhere.
func TestWorkspaceRepoCredEnvSkipsAnUnrecognizedAuthType(t *testing.T) {
	repos := []state.RepositoryEntry{
		{Name: "a", Auth: &state.RepoAuth{Type: "carrier-pigeon", SecretRef: "cred-a"}},
		{Name: "b", Auth: &state.RepoAuth{Type: "https", SecretRef: "cred-b"}},
	}
	env := workspaceRepoCredEnv(repos)
	if len(env) != 1 {
		t.Fatalf("got %d env vars, want exactly one (the unrecognized-type repo skipped): %+v", len(env), env)
	}
	// Position is preserved (design D5): the surviving credential is still
	// named by its ORIGINAL index, 1, not renumbered to 0 once "a" is
	// skipped.
	if env[0].Name != "REPO_CRED_1" {
		t.Fatalf("got %q, want REPO_CRED_1 (position preserved past the skipped entry)", env[0].Name)
	}
	if env[0].ValueFrom == nil || env[0].ValueFrom.SecretKeyRef == nil ||
		env[0].ValueFrom.SecretKeyRef.Name != "cred-b" || env[0].ValueFrom.SecretKeyRef.Key != "token" {
		t.Fatalf("unexpected valueFrom: %+v", env[0].ValueFrom)
	}
}

// workspaceSyncContainer writes WORKSPACE_AGENT_FILE only when the
// conversation resolved one -- absent, the init container gets no such
// variable at all (parseAgentFile treats a blank env var as none).
func TestWorkspaceSyncContainerCarriesAgentFileWhenResolved(t *testing.T) {
	mount := corev1.VolumeMount{Name: "workspace", MountPath: workspaceMountPath}

	withoutAgentFile := workspaceSyncContainer(&state.ConversationRecord{}, Config{WorkspaceSyncImage: "ws:1"}, mount)
	for _, e := range withoutAgentFile.Env {
		if e.Name == "WORKSPACE_AGENT_FILE" {
			t.Fatalf("no agent file resolved, but WORKSPACE_AGENT_FILE is present: %+v", e)
		}
	}

	conv := &state.ConversationRecord{AgentFile: &state.AgentFileRef{Repo: "infra", Path: "agents/ops.md"}}
	withAgentFile := workspaceSyncContainer(conv, Config{WorkspaceSyncImage: "ws:1"}, mount)
	found := false
	for _, e := range withAgentFile.Env {
		if e.Name == "WORKSPACE_AGENT_FILE" {
			found = true
			if e.Value != `{"repo":"infra","path":"agents/ops.md"}` {
				t.Fatalf("got %q", e.Value)
			}
		}
	}
	if !found {
		t.Fatal("a resolved agent file must produce a WORKSPACE_AGENT_FILE env var")
	}
}
