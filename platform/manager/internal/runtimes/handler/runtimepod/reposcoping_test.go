// per-repo-scoping: a `workspace: shared` member narrowed by
// `agents[].repos` or `agents[].subPath` (issue #639) gets MORE THAN ONE
// mount, or a NARROWER one, of the SAME claim — never a second volume, and
// never a mount reaching any part of the owner's tree outside the
// selection. WorkspaceRepos/WorkspaceSubPath are already resolved and
// validated by the time Build runs (conversations/handler/members.go's
// shareWorkspace); nothing here re-resolves or re-validates them.
package runtimepod

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/handler/mcpcompile"
)

// workspaceMountsOf returns every worker-container mount of the workspace
// volume — mount() alone returns only the first, which hides a second mount
// a `repos` selector adds.
func workspaceMountsOf(pod *corev1.Pod) []corev1.VolumeMount {
	var out []corev1.VolumeMount
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.Name == "workspace" {
			out = append(out, m)
		}
	}
	return out
}

func buildSharingMember(conv *state.ConversationRecord) *corev1.Pod {
	return Build(conv, &agentopsv1alpha1.AgentProfile{}, mcpcompile.Result{}, "mcp-cm",
		Resolved{Config: Config{Image: "img", WorkspacePVC: "agentops-workspace"}}, "master-key")
}

// TestReposSelectorMountsEachRepoSeparately is the core of #639's isolation
// claim: a `repos: [app, infra]` member gets exactly those two mounts, each
// a sibling subPath of the owner's tree, and no mount reaching any other
// part of it.
func TestReposSelectorMountsEachRepoSeparately(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "member-h", ID: "member-h-id", WorkspaceOwnerID: "owner-id-4",
		WorkspaceRepos: []string{"app", "infra"},
	}
	pod := buildSharingMember(conv)

	mounts := workspaceMountsOf(pod)
	if len(mounts) != 2 {
		t.Fatalf("expected exactly 2 workspace mounts, got %+v", mounts)
	}
	want := map[string]string{ // mountPath -> subPath
		workspaceMountPath + "/app":   "owner-id-4/app",
		workspaceMountPath + "/infra": "owner-id-4/infra",
	}
	for _, m := range mounts {
		subPath, ok := want[m.MountPath]
		if !ok {
			t.Fatalf("unexpected mount path %q", m.MountPath)
		}
		if m.SubPath != subPath {
			t.Fatalf("mount %q subPath = %q, want %q", m.MountPath, m.SubPath, subPath)
		}
	}
}

// TestSubPathSelectorMountsThatDirectoryAtTheWorkspaceRoot is #639's other
// shape: a `subPath` member still mounts at /workspace (never a renamed
// path — claude-code keys sessions by cwd, docs/concepts.md), but the
// claim's subPath reaches only the named sub-directory of the owner's tree.
func TestSubPathSelectorMountsThatDirectoryAtTheWorkspaceRoot(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "member-i", ID: "member-i-id", WorkspaceOwnerID: "owner-id-5",
		WorkspaceSubPath: "services/billing",
	}
	pod := buildSharingMember(conv)

	mounts := workspaceMountsOf(pod)
	if len(mounts) != 1 {
		t.Fatalf("expected exactly 1 workspace mount, got %+v", mounts)
	}
	if mounts[0].MountPath != workspaceMountPath {
		t.Fatalf("mount path = %q, want %q", mounts[0].MountPath, workspaceMountPath)
	}
	if mounts[0].SubPath != "owner-id-5/services/billing" {
		t.Fatalf("subPath = %q, want %q", mounts[0].SubPath, "owner-id-5/services/billing")
	}
}

// TestNoSelectorStillMountsTheWholeOwnerTree is the regression half: a
// sharing member naming neither selector keeps mounting the owner's whole
// tree at /workspace, exactly as member-workspace-sharing shipped it.
func TestNoSelectorStillMountsTheWholeOwnerTree(t *testing.T) {
	conv := &state.ConversationRecord{
		Name: "member-j", ID: "member-j-id", WorkspaceOwnerID: "owner-id-6",
	}
	pod := buildSharingMember(conv)

	mounts := workspaceMountsOf(pod)
	if len(mounts) != 1 {
		t.Fatalf("expected exactly 1 workspace mount, got %+v", mounts)
	}
	if mounts[0].MountPath != workspaceMountPath || mounts[0].SubPath != "owner-id-6" {
		t.Fatalf("mount = %+v, want mountPath %q subPath %q", mounts[0], workspaceMountPath, "owner-id-6")
	}
}
