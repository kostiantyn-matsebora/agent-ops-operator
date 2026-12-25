// multi-repo-workspace tasks 4.2/4.3: the work unit's `agentFile` field, and
// the `<repo>:<path>` qualifier `prompt`/`replyPrompt` may carry.
package dispatch

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

func oneRepo() []state.RepositoryEntry {
	return []state.RepositoryEntry{{Name: "app", URL: "https://example.com/app.git"}}
}

func twoRepos() []state.RepositoryEntry {
	return []state.RepositoryEntry{
		{Name: "app", URL: "https://example.com/app.git"},
		{Name: "infra", URL: "https://example.com/infra.git"},
	}
}

// --- workspacePath / agentFile -------------------------------------------

func TestWorkspacePathForTheSoleRepository(t *testing.T) {
	if got := workspacePath(oneRepo(), "", "agents/ops.md"); got != "/workspace/agents/ops.md" {
		t.Fatalf("workspacePath = %q, want the path directly under /workspace", got)
	}
	// repo is ignored outright with exactly one repository (spec: "optional
	// when exactly one repository resolves").
	if got := workspacePath(oneRepo(), "app", "agents/ops.md"); got != "/workspace/agents/ops.md" {
		t.Fatalf("workspacePath = %q, a named repo must not add a path segment with only one repository", got)
	}
}

func TestWorkspacePathForTwoOrMoreRepositories(t *testing.T) {
	if got := workspacePath(twoRepos(), "infra", "agents/ops.md"); got != "/workspace/infra/agents/ops.md" {
		t.Fatalf("workspacePath = %q, want /workspace/infra/agents/ops.md", got)
	}
}

// TestAgentFileReachesTheWorkUnitAsAnAbsolutePath is task 4.2's own test for
// both layouts: one repository (agentFile.Repo empty) and two or more
// (agentFile.Repo required and used).
func TestAgentFileReachesTheWorkUnitAsAnAbsolutePath(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	c.Repositories = oneRepo()
	c.AgentFile = &state.AgentFileRef{Path: "agents/reviewer.md"}
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.AgentFile != "/workspace/agents/reviewer.md" {
		t.Fatalf("AgentFile = %q, want the one-repository absolute path", u.AgentFile)
	}
	if u.Agent != profile().Spec.Agent {
		t.Fatalf("Agent = %q, want it left exactly as it already resolved (AgentFile rides beside it)", u.Agent)
	}

	c2 := conv(state.InputItem{ID: "i2", Type: state.InputTask, Payload: "x"})
	c2.Repositories = twoRepos()
	c2.AgentFile = &state.AgentFileRef{Repo: "infra", Path: "agents/ops.md"}
	u2, _, ok2, err2 := dispatchNext(c2, profile())
	if err2 != nil || !ok2 {
		t.Fatal(err2, ok2)
	}
	if u2.AgentFile != "/workspace/infra/agents/ops.md" {
		t.Fatalf("AgentFile = %q, want the two-repository absolute path", u2.AgentFile)
	}
}

// TestNoAgentFileLeavesTheWorkUnitFieldEmpty: a conversation that resolved
// no agentFile must not send one, or a runtime would read an empty string as
// "use the agent file at /workspace" rather than "none declared".
func TestNoAgentFileLeavesTheWorkUnitFieldEmpty(t *testing.T) {
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	u, _, ok, err := dispatchNext(c, profile())
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.AgentFile != "" {
		t.Fatalf("AgentFile = %q, want empty: this conversation resolved none", u.AgentFile)
	}
}

// --- prompt / replyPrompt qualifier ---------------------------------------

// TestPlainPromptPathWithOneRepository: no qualifier, resolves under the
// sole repository's root (= /workspace itself).
func TestPlainPromptPathWithOneRepository(t *testing.T) {
	p := profile()
	p.Spec.Prompt = "prompts/review.md"
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	c.Repositories = oneRepo()
	u, _, ok, err := dispatchNext(c, p)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.PromptFile != "/workspace/prompts/review.md" {
		t.Fatalf("PromptFile = %q, want the plain path resolved under /workspace", u.PromptFile)
	}
}

// TestQualifiedPromptPathWithTwoRepositories: the `<repo>:<path>` form
// names a different repository than the agent file's own.
func TestQualifiedPromptPathWithTwoRepositories(t *testing.T) {
	p := profile()
	p.Spec.Prompt = "app:prompts/review.md"
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	c.Repositories = twoRepos()
	c.AgentFile = &state.AgentFileRef{Repo: "infra", Path: "agents/ops.md"}
	u, _, ok, err := dispatchNext(c, p)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.PromptFile != "/workspace/app/prompts/review.md" {
		t.Fatalf("PromptFile = %q, want the qualifier's named repo, not the agentFile's", u.PromptFile)
	}
}

// TestUnqualifiedPromptDefaultsToTheAgentFilesRepository: no qualifier, two
// repositories, an agentFile set — the prompt resolves against the agent
// file's own repository per the spec's resolution rule.
func TestUnqualifiedPromptDefaultsToTheAgentFilesRepository(t *testing.T) {
	p := profile()
	p.Spec.Prompt = "prompts/review.md"
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	c.Repositories = twoRepos()
	c.AgentFile = &state.AgentFileRef{Repo: "infra", Path: "agents/ops.md"}
	u, _, ok, err := dispatchNext(c, p)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.PromptFile != "/workspace/infra/prompts/review.md" {
		t.Fatalf("PromptFile = %q, want the agent file's own repository (infra)", u.PromptFile)
	}
}

// TestColonInAnUnqualifiedPathIsNotMisparsed is the task's own "name with a
// colon" case: a path that happens to contain `:` but whose left-hand side
// names no resolved repository must stay a plain path, verbatim.
func TestColonInAnUnqualifiedPathIsNotMisparsed(t *testing.T) {
	p := profile()
	p.Spec.Prompt = "notes:todo.md"
	c := conv(state.InputItem{ID: "i1", Type: state.InputTask, Payload: "x"})
	c.Repositories = oneRepo() // "app" — "notes" names nothing in this list
	u, _, ok, err := dispatchNext(c, p)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.PromptFile != "/workspace/notes:todo.md" {
		t.Fatalf("PromptFile = %q, want the colon kept literal in the plain path", u.PromptFile)
	}
}

// TestReplyPromptIsResolvedTheSameWay pins replyPrompt on the SAME terms as
// prompt — it is a separate profile field but goes through the same
// resolution.
func TestReplyPromptIsResolvedTheSameWay(t *testing.T) {
	p := profile()
	p.Spec.ReplyPrompt = "infra:prompts/reply.md"
	c := conv(state.InputItem{ID: "r1", Type: state.InputReply, Payload: "second"})
	c.Repositories = twoRepos()
	c.RuntimeContextID = "ctx-1" // a handle to continue, or the reply degrades to a task
	u, _, ok, err := dispatchNext(c, p)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	if u.PromptFile != "/workspace/infra/prompts/reply.md" {
		t.Fatalf("PromptFile = %q, want replyPrompt resolved the same way as prompt", u.PromptFile)
	}
}
