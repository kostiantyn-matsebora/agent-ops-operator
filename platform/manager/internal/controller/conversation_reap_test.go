package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

// A runtime pod that failed OUTRIGHT before the harness container ever ran
// (the workspace-sync init container among the causes, design D9) is routed
// through reapUnstartedPod. If the pod's own deletion fails for a reason
// OTHER than already-gone, Reconcile must propagate that error rather than
// swallow it and carry on as though the pod had been reaped.
func TestReconcilePropagatesAReapDeleteFailureOnAnOutrightFailedPod(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	conv := claimTestConv("conv-reap")
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      runtimepod.PodName("conv-reap"),
			Namespace: claimTestNS,
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{{
				Name: "workspace-sync",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 1, Message: `repository "infra": clone failed`,
				}},
			}},
			// No "harness" entry at all: the agent container never ran.
		},
	}
	assignUIDs([]runtime.Object{conv, pod})
	inner := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithRuntimeObjects(conv, pod).Build()
	c := deleteFailingClient{inner}

	r := &ConversationReconciler{
		Client:        c,
		Conversations: claimStore(inner),
		Runs:          claimRunsCollection(inner),
		Namespaces:    namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
	}

	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: claimTestNS, Name: "conv-reap"},
	})
	if err == nil {
		t.Fatal("expected the pod's Delete failure to propagate out of Reconcile")
	}
	if err != errDeleteBoom {
		t.Fatalf("got %v, want the Delete failure itself (errDeleteBoom)", err)
	}
}
