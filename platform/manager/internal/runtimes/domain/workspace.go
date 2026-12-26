package domain

import (
	"fmt"
	"sort"
	"strings"
)

// The four workspace-layout causes multi-repo-workspace's "An inconsistent
// declaration is refused at resolution" names — each its own stable Reason,
// so a Ready condition failing on one of these NAMES which, rather than
// sharing "MissingReferences" with every dangling ref.
const (
	// ReasonAgentFileRepoUnresolved: agentFile.repo, or a prompt/replyPrompt
	// qualifier, names a repository not in the resolved list.
	ReasonAgentFileRepoUnresolved = "AgentFileRepoUnresolved"
	// ReasonAgentFileRepoRequired: agentFile is declared with no repo while
	// two or more repositories resolve — nothing to disambiguate with.
	ReasonAgentFileRepoRequired = "AgentFileRepoRequired"
	// ReasonWorkingDirUnresolved: workingDir names a repository not in the
	// resolved list.
	ReasonWorkingDirUnresolved = "WorkingDirUnresolved"
	// ReasonWorkingDirNeedsRepositories: workingDir is set with fewer than
	// two repositories resolved.
	ReasonWorkingDirNeedsRepositories = "WorkingDirNeedsRepositories"
)

// Layout is a holder's resolved workspace declaration, as plain data: the names
// of the repositories that resolved, and the fields that must agree with them.
type Layout struct {
	// Repositories is the resolved repository names, in declaration order.
	Repositories []string
	// HasAgentFile says agentFile is declared; AgentFileRepo is its repo ("" when
	// none was named).
	HasAgentFile  bool
	AgentFileRepo string
	WorkingDir    string
	// Prompt and ReplyPrompt are the profile's two prompt paths, each with an
	// optional `<repo>:<path>` qualifier.
	Prompt      string
	ReplyPrompt string
}

// LayoutProblem reports the FIRST workspace-layout cause a layout holds —
// multi-repo-workspace's "An inconsistent declaration is refused at
// resolution" — or ok=false when none applies. The order is agentFile, then
// workingDir, then the prompt qualifier, then the replyPrompt qualifier.
func LayoutProblem(l Layout) (reason, message string, ok bool) {
	names := nameSet(l.Repositories)

	if reason, message, ok := agentFileProblem(l, names); ok {
		return reason, message, true
	}
	if reason, message, ok := workingDirProblem(l, names); ok {
		return reason, message, true
	}
	if reason, message, ok := promptQualifierProblem(names, "prompt", l.Prompt); ok {
		return reason, message, true
	}
	return promptQualifierProblem(names, "replyPrompt", l.ReplyPrompt)
}

// agentFileProblem is the agentFile half of the layout check: a repo named
// that is not resolved, or none named with two or more to choose from.
func agentFileProblem(l Layout, names map[string]bool) (reason, message string, ok bool) {
	if !l.HasAgentFile {
		return "", "", false
	}
	switch {
	case l.AgentFileRepo == "" && len(l.Repositories) >= 2:
		return ReasonAgentFileRepoRequired,
			"agentFile.repo is required to disambiguate the resolved repositories " + formatRepoNames(names), true
	case l.AgentFileRepo != "" && !names[l.AgentFileRepo]:
		return ReasonAgentFileRepoUnresolved,
			fmt.Sprintf("agentFile.repo %q is not in the resolved repositories %s",
				l.AgentFileRepo, formatRepoNames(names)), true
	}
	return "", "", false
}

// workingDirProblem is the workingDir half: set with fewer than two
// repositories, or naming one that is not resolved.
func workingDirProblem(l Layout, names map[string]bool) (reason, message string, ok bool) {
	if l.WorkingDir == "" {
		return "", "", false
	}
	switch {
	case len(l.Repositories) < 2:
		return ReasonWorkingDirNeedsRepositories,
			fmt.Sprintf("workingDir %q needs two or more resolved repositories, got %d",
				l.WorkingDir, len(l.Repositories)), true
	case !names[l.WorkingDir]:
		return ReasonWorkingDirUnresolved,
			fmt.Sprintf("workingDir %q is not in the resolved repositories %s",
				l.WorkingDir, formatRepoNames(names)), true
	}
	return "", "", false
}

// promptRepoQualifier extracts the `<repo>` name from a prompt path's
// optional `<repo>:<path>` qualifier (design D7: "A repo name is a DNS
// label and holds no `:`, so the first colon splits unambiguously"). This
// is enough to VALIDATE the name against the resolved list — the actual
// split used to load the file at dispatch time is dispatch's.
func promptRepoQualifier(path string) (repo string, ok bool) {
	i := strings.IndexByte(path, ':')
	if i < 0 {
		return "", false
	}
	return path[:i], true
}

// promptQualifierProblem reports the ReasonAgentFileRepoUnresolved cause —
// the same one a dangling agentFile.repo reports, since both are "a repo
// name this holder's resolved list does not contain" — for a dangling
// prompt/replyPrompt qualifier. label names which field in the message.
func promptQualifierProblem(names map[string]bool, label, path string) (reason, message string, ok bool) {
	repo, qualified := promptRepoQualifier(path)
	if !qualified || names[repo] {
		return "", "", false
	}
	return ReasonAgentFileRepoUnresolved,
		fmt.Sprintf("%s's %q qualifier is not in the resolved repositories %s", label, repo, formatRepoNames(names)), true
}

// nameSet is the resolved list's names, for a membership check.
func nameSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

// formatRepoNames renders a resolved list's names sorted, for a stable
// message.
func formatRepoNames(names map[string]bool) string {
	out := make([]string, 0, len(names))
	for n := range names {
		out = append(out, n)
	}
	sort.Strings(out)
	return "[" + strings.Join(out, ", ") + "]"
}
