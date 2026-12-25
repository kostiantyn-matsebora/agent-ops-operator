package dispatch

import (
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// workspaceRoot is the ONE mount point every runtime pod carries as
// WORKSPACE (multi-repo-workspace design D7, runtimepod.workspaceMountPath).
// Duplicated as a literal rather than imported: internal/dispatch builds
// the work unit the runtime reads, internal/runtimes/handler/runtimepod builds the pod the
// runtime runs in, and neither package has a reason to depend on the
// other for one path string both already agree on by contract.
const workspaceRoot = "/workspace"

// workspacePath resolves a repository-relative path to its absolute
// location under /workspace, following the count-dependent layout design
// D3 fixes: the sole repository IS /workspace, so repo is ignored; two or
// more lay out side by side at /workspace/<name>, so repo selects one.
//
// repo empty with two or more repositories is a declaration the holder's
// Ready condition is meant to have already refused (multi-repo-workspace's
// "An inconsistent declaration is refused at resolution" requirement) —
// this falls back to the workspace root rather than panicking, since a
// work unit still has to be produced for whatever got this far.
func workspacePath(repos []state.RepositoryEntry, repo, path string) string {
	if len(repos) >= 2 && repo != "" {
		return workspaceRoot + "/" + repo + "/" + path
	}
	return workspaceRoot + "/" + path
}

// repoNamed reports whether name matches an entry in repos — the test a
// prompt qualifier's left-hand side must pass before it is treated as one.
func repoNamed(repos []state.RepositoryEntry, name string) bool {
	for _, r := range repos {
		if r.Name == name {
			return true
		}
	}
	return false
}

// splitPromptQualifier splits a prompt/replyPrompt value on an optional
// `<repo>:<path>` qualifier (design D7: "a repo name is a DNS label and
// holds no `:`, so the first colon splits unambiguously"). The candidate
// left of the first `:` is a qualifier ONLY when it names a repository
// that actually resolved — otherwise the whole string is a plain path, so
// a path that merely CONTAINS a colon (`notes:ideas.md`, no repository
// named `notes`) is never misparsed as naming one.
func splitPromptQualifier(raw string, repos []state.RepositoryEntry) (repo, path string) {
	if i := strings.IndexByte(raw, ':'); i >= 0 {
		if candidate := raw[:i]; repoNamed(repos, candidate) {
			return candidate, raw[i+1:]
		}
	}
	return "", raw
}

// resolvePromptPath turns a profile's `prompt`/`replyPrompt` field into the
// absolute path under /workspace the runtime reads it at. Empty stays
// empty — a profile with no file for this lane sets nothing, and the
// built-in template lane applies instead.
//
// Per the "An agent file is named by location" requirement, prompt and
// replyPrompt resolve against the agent file's own repository when the
// value carries no qualifier, or the sole repository when there is no
// agentFile — a qualifier, when present, names a different entry outright.
func resolvePromptPath(raw string, repos []state.RepositoryEntry, agentFile *state.AgentFileRef) string {
	if raw == "" {
		return ""
	}
	repo, path := splitPromptQualifier(raw, repos)
	if repo == "" && agentFile != nil {
		repo = agentFile.Repo
	}
	return workspacePath(repos, repo, path)
}
