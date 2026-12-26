package handler

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/capspec"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
)

// WorkspaceLayoutProblem reports the FIRST workspace-layout cause a resolved
// capability's repositories/agentFile/workingDir/prompts hold — multi-repo-
// workspace's "An inconsistent declaration is refused at resolution" — or
// ok=false when none applies. The rule is domain.LayoutProblem; this reads the
// holder's capability and profile and maps them onto its plain facts.
//
// Checked HERE, on the HOLDER (Pipeline or Coordinator), never on
// AgentProfile/AgentCapability admission (design D8): the cross-object
// cases need the RESOLVED list, which exists only once a holder settles
// which one — the capability's or the profile's — wins. CEL on the two CRDs
// already covers what one object alone can express.
//
// The caller checks this ONLY once every dangling ref is already resolved
// (len(missing) == 0): a profile or capability that cannot even be read is
// reported there, under "MissingReferences", and asking this question of an
// unresolved capability would just repeat that refusal under a different
// name.
func WorkspaceLayoutProblem(ctx context.Context, c client.Reader, namespace string,
	capability agentopsv1alpha1.AgentCapabilitySpec) (reason, message string, ok bool) {

	resolved := capspec.ResolveRepositories(ctx, c, namespace, capability)
	layout := domain.Layout{
		Repositories: repoNames(resolved.Repositories),
		WorkingDir:   resolved.WorkingDir,
	}
	if resolved.AgentFile != nil {
		layout.HasAgentFile, layout.AgentFileRepo = true, resolved.AgentFile.Repo
	}
	layout.Prompt, layout.ReplyPrompt = promptsOf(ctx, c, namespace, capability)
	return domain.LayoutProblem(layout)
}

// promptsOf reads both prompt fields off the capability's named profile —
// the ONLY place either lives (AgentCapabilitySpec carries neither). A
// profile that cannot be read, or no ProfileRef at all, answers "","": its
// dangling ref is already named under "MissingReferences", and a holder
// resolving to no profile has no prompt to qualify.
func promptsOf(ctx context.Context, c client.Reader, namespace string,
	capability agentopsv1alpha1.AgentCapabilitySpec) (prompt, replyPrompt string) {

	profileName := capability.ProfileName()
	if profileName == "" {
		return "", ""
	}
	var profile agentopsv1alpha1.AgentProfile
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: profileName}, &profile); err != nil {
		return "", ""
	}
	return profile.Spec.Prompt, profile.Spec.ReplyPrompt
}

// repoNames is the resolved list's names.
func repoNames(repos []agentopsv1alpha1.RepositoryEntry) []string {
	out := make([]string, 0, len(repos))
	for _, r := range repos {
		out = append(out, r.Name)
	}
	return out
}
