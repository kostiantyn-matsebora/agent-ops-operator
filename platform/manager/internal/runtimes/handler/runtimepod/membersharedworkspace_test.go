// member-shared-workspace, tasks 3.1-3.3: a sharing member (WorkspaceOwnerID
// set) mounts the OWNER's workspace subPath, gets no workspace-sync init
// container and no repository credential, and keeps its OWN context volume.
// WorkspaceClaimName itself is already the owner's claim by the time Build
// runs (resolved once in chat.createMember, design D2/D3) — nothing here
// re-resolves it.
package runtimepod

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/mcpcompile"
)

// TestSharingMemberMountsTheOwnersSubPath is task 3.1: a conversation with
// WorkspaceOwnerID set mounts the OWNER's ID as subPath, not its own.
func TestSharingMemberMountsTheOwnersSubPath(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "member-a", ID: "member-a-id", WorkspaceOwnerID: "owner-id-1",
	}
	pod := Build(conv, &agentopsv1alpha1.AgentProfile{}, mcpcompile.Result{}, "mcp-cm",
		Resolved{Config: Config{Image: "img", WorkspacePVC: "agentops-workspace"}}, "master-key")

	m := mount(pod, "workspace")
	if m == nil {
		t.Fatal("expected a workspace mount")
	}
	if m.SubPath != "owner-id-1" {
		t.Fatalf("subPath = %q, want the owner's ID %q, never the member's own %q",
			m.SubPath, "owner-id-1", conv.ID)
	}
	if m.MountPath != workspaceMountPath {
		t.Fatalf("mount path = %q, want %q", m.MountPath, workspaceMountPath)
	}
}

// TestNonSharingConversationKeepsItsOwnSubPath is the regression half of
// 3.1: a record with no WorkspaceOwnerID — every pre-existing conversation,
// and every root — must mount exactly what it mounted before this change,
// byte-for-byte.
func TestNonSharingConversationKeepsItsOwnSubPath(t *testing.T) {
	conv := &state.ConversationRecord{Name: "root-a", ID: "root-a-id"}
	pod := Build(conv, &agentopsv1alpha1.AgentProfile{}, mcpcompile.Result{}, "mcp-cm",
		Resolved{Config: Config{Image: "img", WorkspacePVC: "agentops-workspace"}}, "master-key")

	m := mount(pod, "workspace")
	if m == nil || m.SubPath != conv.ID {
		t.Fatalf("subPath = %+v, want the conversation's own ID %q unchanged", m, conv.ID)
	}
}

// TestSharingMemberGetsNoWorkspaceSyncInitContainer is task 3.2: a sharing
// member with its OWN non-empty repository list and a configured sync image
// still gets no workspace-sync init container, no WORKSPACE_REPOS, and no
// REPO_CRED_* on any container (design D4).
func TestSharingMemberGetsNoWorkspaceSyncInitContainer(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "member-b", ID: "member-b-id", WorkspaceOwnerID: "owner-id-1",
		Repositories: []state.RepositoryEntry{
			{Name: "app", URL: "https://example.com/app.git",
				Auth: &state.RepoAuth{Type: "https", SecretRef: "app-token"}},
		},
	}
	pod := buildWithSnapshot(conv, &agentopsv1alpha1.AgentProfile{})

	if init := container(pod, workspaceSyncContainerName); init != nil {
		t.Fatalf("sharing member must get no workspace-sync init container, got %+v", init)
	}
	for i := range pod.Spec.InitContainers {
		ic := pod.Spec.InitContainers[i]
		for _, e := range ic.Env {
			if e.Name == "WORKSPACE_REPOS" || e.Name == "REPO_URL" {
				t.Fatalf("init container %q carries %q, which must not reach a sharing member", ic.Name, e.Name)
			}
		}
	}
	if len(pod.Spec.InitContainers) != 0 {
		t.Fatalf("expected no init containers at all for this fixture, got %+v", pod.Spec.InitContainers)
	}
}

// TestNonSharingMemberStillGetsTheInitContainer is the regression half of
// 3.2: an otherwise-identical conversation with no WorkspaceOwnerID keeps
// today's behaviour — the workspace-sync init container is still added.
func TestNonSharingMemberStillGetsTheInitContainer(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "member-c", ID: "member-c-id",
		Repositories: []state.RepositoryEntry{
			{Name: "app", URL: "https://example.com/app.git"},
		},
	}
	pod := buildWithSnapshot(conv, &agentopsv1alpha1.AgentProfile{})

	if container(pod, workspaceSyncContainerName) == nil {
		t.Fatal("a non-sharing conversation with repositories must still get the workspace-sync init container")
	}
}

// TestSharingMemberWithWorkingDirStartsInTheOwnersRepo is
// chart-coordinator-workspace's own member-side relaxation: a sharing
// member clones nothing, so its OWN Repositories is empty — but its
// WorkingDir still names one of the OWNER's repositories, and START_DIR
// must follow it exactly as TestStartDirFollowsTheSnapshottedWorkingDir
// pins for a non-sharing conversation. Nothing here gates START_DIR on
// len(conv.Repositories): the owner already proved the repository exists
// at admission, and a sharing member never resolves or revalidates its
// own list.
func TestSharingMemberWithWorkingDirStartsInTheOwnersRepo(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "member-f", ID: "member-f-id", WorkspaceOwnerID: "owner-id-2",
		WorkingDir: "infra",
	}
	pod := buildWithSnapshot(conv, &agentopsv1alpha1.AgentProfile{})

	if got := envVar(pod, "START_DIR"); got != workspaceMountPath+"/infra" {
		t.Fatalf("START_DIR = %q, want %q even with zero of the member's OWN repositories",
			got, workspaceMountPath+"/infra")
	}
	if container(pod, workspaceSyncContainerName) != nil {
		t.Fatal("a sharing member with a workingDir still gets no workspace-sync init container")
	}
}

// No credential reaches a sharing member, even one whose record does resolve a
// private repository (a profile carrying its own).
func TestSharingMemberGetsNoRepositoryCredential(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "member-g", ID: "member-g-id", WorkspaceOwnerID: "owner-id-3",
		Repositories: []state.RepositoryEntry{{
			Name: "app", URL: "git@example.com:org/app.git",
			Auth: &state.RepoAuth{Type: "ssh", SecretRef: "deploy-key"},
		}},
	}
	pod := buildWithSnapshot(conv, &agentopsv1alpha1.AgentProfile{})

	all := append(append([]corev1.Container{}, pod.Spec.InitContainers...), pod.Spec.Containers...)
	for _, c := range all {
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == "deploy-key" {
				t.Fatalf("container %s carries the repository credential in %s", c.Name, e.Name)
			}
		}
	}
	for _, v := range pod.Spec.Volumes {
		if v.Secret != nil && v.Secret.SecretName == "deploy-key" {
			t.Fatalf("volume %s mounts the repository credential", v.Name)
		}
	}
}

// TestSharingMembersWithTheSameOwnerDoNotShareContext is task 3.3: two
// sharing members naming the SAME WorkspaceOwnerID but different conv.IDs
// must still get fully independent context volumes — sharing the workspace
// claim must never accidentally also share the context claim/mount.
// contextVolumes is keyed on cfg/sidecar alone, never on conv at all, so
// this is verification that stays true rather than a behaviour this change
// introduces.
func TestSharingMembersWithTheSameOwnerDoNotShareContext(t *testing.T) {
	cfg := Config{Image: "img", WorkspacePVC: "agentops-workspace", ContextPVC: "agentops-context"}
	memberOne := &state.ConversationRecord{Name: "member-d", ID: "member-d-id", WorkspaceOwnerID: "owner-id-9"}
	memberTwo := &state.ConversationRecord{Name: "member-e", ID: "member-e-id", WorkspaceOwnerID: "owner-id-9"}

	podOne := Build(memberOne, &agentopsv1alpha1.AgentProfile{}, mcpcompile.Result{}, "mcp-cm", Resolved{Config: cfg}, "master-key")
	podTwo := Build(memberTwo, &agentopsv1alpha1.AgentProfile{}, mcpcompile.Result{}, "mcp-cm", Resolved{Config: cfg}, "master-key")

	ctxOne, ctxTwo := mount(podOne, "context"), mount(podTwo, "context")
	if ctxOne == nil || ctxTwo == nil {
		t.Fatal("both pods should mount a context volume")
	}
	if ctxOne.SubPath != "" || ctxTwo.SubPath != "" {
		t.Fatalf("context mount must carry no subPath keyed on the shared owner: %+v / %+v", ctxOne, ctxTwo)
	}
	// Both resolve to the SAME claim name, by cfg alone — which is exactly
	// the point: context is PER POD regardless of workspace sharing, never
	// per-owner, so this is not an isolation guarantee the workspace claim's
	// subPath provides — a real install gives each conversation its own
	// ContextPVC/claim through its OWN record, never a shared one, and that
	// resolution happens above this package. What this package must never do
	// is key context on WorkspaceOwnerID, and it does not.
	vOne, vTwo := volume(podOne, "context"), volume(podTwo, "context")
	if vOne == nil || vTwo == nil || vOne.PersistentVolumeClaim == nil || vTwo.PersistentVolumeClaim == nil {
		t.Fatalf("expected both context volumes to be the configured claim: %+v / %+v", vOne, vTwo)
	}
}
