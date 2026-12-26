package handler

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// member-shared-workspace design D8: "/close already tears down only the
// pod, ConfigMap and slot and leaves the object and its directory, so a
// member's tree survives with no new code." This is the test D8 names.
//
// Closing an OWNER conversation must only delete ITS OWN pod and MCP
// ConfigMap (the admission slot is pod-backed — invariants.md — so deleting
// the pod frees it with no separate step to assert). It must never delete
// the owner's own Conversation object, and it must leave a SHARING MEMBER
// that records the owner's ID as its workspace owner completely untouched
// — its own record, pod and ConfigMap all survive, exactly as they would
// for any other unrelated conversation.
func TestReconcileClosedOwnerRemovesOnlyItsOwnPodAndConfigMapLeavingASharingMemberUntouched(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	owner := claimTestConv("owner-1")
	owner.Status.Phase = agentopsv1alpha1.ConversationClosed

	// The sharing member: its OWN conversation, naming "owner-1" as the
	// workspace it mounts (member-workspace-sharing). It stays open — this
	// change does not cascade a close from the owner to a sharing member
	// (design D8's rejected alternative), so it is unaffected either way.
	member := claimTestConv("member-1")
	member.Spec.WorkspaceOwnerID = "owner-1"
	member.Status.Phase = agentopsv1alpha1.ConversationWorking

	ownerPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: kernel.PodName("owner-1"), Namespace: claimTestNS,
	}}
	ownerCM := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: domain.MCPConfigMapName("owner-1"), Namespace: claimTestNS,
	}}
	memberPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: kernel.PodName("member-1"), Namespace: claimTestNS,
	}}
	memberCM := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: domain.MCPConfigMapName("member-1"), Namespace: claimTestNS,
	}}

	objs := []runtime.Object{owner, member, ownerPod, ownerCM, memberPod, memberCM}
	assignRuntimeUIDs(objs)
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithRuntimeObjects(objs...).Build()

	r := &ConversationReconciler{
		Client:        c,
		Conversations: claimStore(c),
		Runs:          claimRunsCollection(c),
		Namespaces:    kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
	}

	ownerRec := claimRec(t, r.Conversations, "owner-1")
	if _, err := r.reconcileClosed(context.Background(), ownerRec); err != nil {
		t.Fatalf("reconcileClosed: %v", err)
	}

	// The owner's own workload is torn down.
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: claimTestNS, Name: kernel.PodName("owner-1")}, &corev1.Pod{}); err == nil {
		t.Fatal("the owner's own pod must be deleted on close")
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: claimTestNS, Name: domain.MCPConfigMapName("owner-1")}, &corev1.ConfigMap{}); err == nil {
		t.Fatal("the owner's own MCP ConfigMap must be deleted on close")
	}

	// The owner's own object SURVIVES — /close is a phase, not a deletion
	// (invariants.md), and this is exactly what keeps a sharing member's
	// directory readable: housekeeping's liveness rule (D8) needs either
	// the owner's own record or a member's OwnerID, and nothing here must
	// remove the former on close.
	ownerAfter := claimRec(t, r.Conversations, "owner-1")
	if ownerAfter.Phase != state.PhaseClosed {
		t.Fatalf("owner phase = %q, want %q", ownerAfter.Phase, state.PhaseClosed)
	}

	// The sharing member is completely unaffected: its own record, pod and
	// ConfigMap all survive untouched, so its tree stays readable and it
	// keeps working.
	memberAfter := claimRec(t, r.Conversations, "member-1")
	if memberAfter.WorkspaceOwnerID != "owner-1" {
		t.Fatalf("member's recorded workspace owner = %q, want %q", memberAfter.WorkspaceOwnerID, "owner-1")
	}
	if memberAfter.Phase != string(agentopsv1alpha1.ConversationWorking) {
		t.Fatalf("closing the owner must not touch the member's own phase, got %q", memberAfter.Phase)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: claimTestNS, Name: kernel.PodName("member-1")}, &corev1.Pod{}); err != nil {
		t.Fatalf("the sharing member's own pod must survive the owner's close: %v", err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: claimTestNS, Name: domain.MCPConfigMapName("member-1")}, &corev1.ConfigMap{}); err != nil {
		t.Fatalf("the sharing member's own MCP ConfigMap must survive the owner's close: %v", err)
	}
}
