package handler

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/domain"
)

func fakeWorkspaceValidateClient(t *testing.T, objs ...runtime.Object) *fake.ClientBuilder {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...)
}

// promptsOf, with no ProfileRef at all, answers "","" without ever reaching
// the API server -- a capability with no profile has no prompt to qualify.
func TestPromptsOfNoProfileRefReturnsEmpty(t *testing.T) {
	c := fakeWorkspaceValidateClient(t).Build()
	capability := agentopsv1alpha1.AgentCapabilitySpec{}

	prompt, replyPrompt := promptsOf(context.Background(), c, "ns-a", capability)
	if prompt != "" || replyPrompt != "" {
		t.Fatalf("expected empty prompt/replyPrompt with no ProfileRef, got %q/%q", prompt, replyPrompt)
	}
}

// promptsOf's named profile cannot be read (deleted, or never existed) --
// the dangling ref is already named under "MissingReferences" elsewhere, so
// this answers "","" too rather than erroring.
func TestPromptsOfProfileNotFoundReturnsEmpty(t *testing.T) {
	c := fakeWorkspaceValidateClient(t).Build()
	capability := agentopsv1alpha1.AgentCapabilitySpec{
		ProfileRef: &agentopsv1alpha1.ObjectRef{Name: "ghost-profile"},
	}

	prompt, replyPrompt := promptsOf(context.Background(), c, "ns-a", capability)
	if prompt != "" || replyPrompt != "" {
		t.Fatalf("expected empty prompt/replyPrompt when the profile cannot be read, got %q/%q", prompt, replyPrompt)
	}
}

// promptsOf, given a profile that resolves, reads both prompt fields off it.
func TestPromptsOfReadsBothPromptFieldsOffTheResolvedProfile(t *testing.T) {
	profile := &agentopsv1alpha1.AgentProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "prof-a", Namespace: "ns-a"},
		Spec: agentopsv1alpha1.AgentProfileSpec{
			Prompt:      "a:docs/one.md",
			ReplyPrompt: "a:docs/two.md",
		},
	}
	c := fakeWorkspaceValidateClient(t, profile).Build()
	capability := agentopsv1alpha1.AgentCapabilitySpec{
		ProfileRef: &agentopsv1alpha1.ObjectRef{Name: "prof-a"},
	}

	prompt, replyPrompt := promptsOf(context.Background(), c, "ns-a", capability)
	if prompt != "a:docs/one.md" || replyPrompt != "a:docs/two.md" {
		t.Fatalf("expected both prompt fields off the resolved profile, got %q/%q", prompt, replyPrompt)
	}
}

// WorkspaceLayoutProblem: a dangling replyPrompt qualifier (its repo name
// is not among the resolved repositories) is reported under
// domain.ReasonAgentFileRepoUnresolved, the same cause a dangling prompt qualifier
// reports -- checked only once agentFile and workingDir both pass, and only
// once the prompt qualifier itself (checked first) already passes.
func TestWorkspaceLayoutProblemDanglingReplyPromptQualifier(t *testing.T) {
	profile := &agentopsv1alpha1.AgentProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "prof-a", Namespace: "ns-a"},
		Spec: agentopsv1alpha1.AgentProfileSpec{
			Prompt:      "unqualified-prompt-with-no-colon",
			ReplyPrompt: "ghost-repo:docs/reply.md",
		},
	}
	c := fakeWorkspaceValidateClient(t, profile).Build()
	capability := agentopsv1alpha1.AgentCapabilitySpec{
		ProfileRef: &agentopsv1alpha1.ObjectRef{Name: "prof-a"},
		Repositories: []agentopsv1alpha1.RepositoryEntry{
			{Name: "repo-a", URL: "https://example.invalid/a.git"},
		},
	}

	reason, message, ok := WorkspaceLayoutProblem(context.Background(), c, "ns-a", capability)
	if !ok {
		t.Fatal("expected a workspace-layout problem for the dangling replyPrompt qualifier")
	}
	if reason != domain.ReasonAgentFileRepoUnresolved {
		t.Fatalf("got reason %q, want %q", reason, domain.ReasonAgentFileRepoUnresolved)
	}
	if !containsAll(message, "replyPrompt", "ghost-repo") {
		t.Fatalf("message must name the field and the dangling repo: %q", message)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
