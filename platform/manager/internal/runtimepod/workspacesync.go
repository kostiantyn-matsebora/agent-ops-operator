package runtimepod

import (
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// workspaceMountPath is the ONE path every runtime mounts the checkout at
// (multi-repo-workspace design D10, replacing /data/workspace with no
// migration). WORKSPACE on the agent container always carries this value,
// so a runtime's bootstrap code never has to branch on whether it is set.
const workspaceMountPath = "/workspace"

// workspaceSyncContainerName is the init container's stable name — the
// reaper and an operator reading a pod both key on it.
const workspaceSyncContainerName = "workspace-sync"

// workspaceRepoAuth is the auth shape WORKSPACE_REPOS carries per entry —
// platform/workspace-sync's own RepoAuth (specs/workspace-sync): the TYPE
// only, never the credential. The value travels separately, keyed by
// position (design D5), as a REPO_CRED_<n> env var on this container alone.
type workspaceRepoAuth struct {
	Type string `json:"type"`
}

// workspaceRepoEntry mirrors platform/workspace-sync's own RepoEntry
// (manifest.go) field for field — the two sides of one wire format. Kept as
// its own type, duplicated rather than imported, because the two are
// separate Go modules either side of a pod boundary: nothing should import
// across it.
type workspaceRepoEntry struct {
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Ref     string            `json:"ref"`
	Auth    workspaceRepoAuth `json:"auth"`
	KeepGit *bool             `json:"keepGit"`
}

// workspaceAgentFile mirrors platform/workspace-sync's own AgentFileRef.
type workspaceAgentFile struct {
	Repo string `json:"repo"`
	Path string `json:"path"`
}

// workspaceReposJSON renders the conversation's own snapshotted repository
// list (never the live profile — see Build's own comment) into
// WORKSPACE_REPOS. "" for no repositories, matching workspace-sync's own
// parseRepos treating a blank env var as none.
//
// The error from json.Marshal is deliberately discarded: every field above
// is a plain string or *bool, a shape encoding/json cannot fail to encode.
func workspaceReposJSON(repos []state.RepositoryEntry) string {
	if len(repos) == 0 {
		return ""
	}
	out := make([]workspaceRepoEntry, len(repos))
	for i, r := range repos {
		keepGit := r.KeepGit
		entry := workspaceRepoEntry{Name: r.Name, URL: r.URL, Ref: r.Ref, KeepGit: &keepGit}
		if r.Auth != nil {
			entry.Auth.Type = r.Auth.Type
		}
		out[i] = entry
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// workspaceAgentFileJSON renders the resolved agent file as
// WORKSPACE_AGENT_FILE, "" when the conversation declares none.
func workspaceAgentFileJSON(f *state.AgentFileRef) string {
	if f == nil {
		return ""
	}
	b, _ := json.Marshal(workspaceAgentFile{Repo: f.Repo, Path: f.Path})
	return string(b)
}

// workspaceRepoCredSecretKey is the Secret key a repository's credential
// lives under — the same keys the now-removed single-repository auth env
// (podspec.go's former repoAuthParts) read, so one Secret shape serves both
// the deprecated and the current path.
func workspaceRepoCredSecretKey(authType string) string {
	switch authType {
	case string(agentopsv1alpha1.RepoAuthSSH):
		return "sshKey"
	case string(agentopsv1alpha1.RepoAuthHTTPS):
		return "token"
	default:
		return ""
	}
}

// workspaceRepoCredEnv builds one REPO_CRED_<n> valueFrom per credentialed
// repository, keyed by its zero-based position in the FULL list (design
// D5) — the credential is named by position because a repository name may
// hold characters an environment variable name cannot. This is the ONLY
// place any of these Secrets is read into the pod: never on the agent
// container, which is the whole of the boundary workspace-sync exists for.
func workspaceRepoCredEnv(repos []state.RepositoryEntry) []corev1.EnvVar {
	var env []corev1.EnvVar
	for i, r := range repos {
		if r.Auth == nil || r.Auth.SecretRef == "" {
			continue
		}
		key := workspaceRepoCredSecretKey(r.Auth.Type)
		if key == "" {
			continue
		}
		env = append(env, corev1.EnvVar{
			Name: repoCredEnvName(i),
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: r.Auth.SecretRef},
					Key:                  key,
				},
			},
		})
	}
	return env
}

// repoCredEnvName names the credential env var for the repository at
// zero-based position idx — platform/workspace-sync/manifest.go's own
// repoCredEnv, duplicated rather than imported for the same reason
// workspaceRepoEntry is.
func repoCredEnvName(idx int) string {
	return fmt.Sprintf("REPO_CRED_%d", idx)
}

// workspaceSyncContainer builds the init container that clones every
// resolved repository before the agent starts (specs/workspace-sync). It is
// an ORDINARY init container, not a native sidecar: it must run to
// completion before the agent container exists, and nothing needs it
// afterwards.
//
// mount is the SAME workspace volume mount the agent container uses — one
// volume, one subPath, so the clone lands exactly where the agent will look
// for it.
func workspaceSyncContainer(conv *state.ConversationRecord, cfg Config, mount corev1.VolumeMount) corev1.Container {
	env := []corev1.EnvVar{
		{Name: "WORKSPACE_REPOS", Value: workspaceReposJSON(conv.Repositories)},
		{Name: "WORKSPACE", Value: workspaceMountPath},
	}
	if conv.AgentFile != nil {
		env = append(env, corev1.EnvVar{Name: "WORKSPACE_AGENT_FILE", Value: workspaceAgentFileJSON(conv.AgentFile)})
	}
	// Credentials LAST and on no other container: nothing above this line
	// needs them, and nothing below reaches the agent (design D4/D5).
	env = append(env, workspaceRepoCredEnv(conv.Repositories)...)

	return corev1.Container{
		Name:         workspaceSyncContainerName,
		Image:        cfg.WorkspaceSyncImage,
		Env:          env,
		VolumeMounts: []corev1.VolumeMount{mount},
	}
}
