package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// vanishedRunFixture is a conversation whose pod has exited with a run
// inflight on a real bus claim, and no Router wired.
func vanishedRunFixture(t *testing.T) (*ConversationReconciler, commandbus.Bus, commandbus.Task) {
	t.Helper()
	r, _, task := heldRunFixture(t, corev1.PodSucceeded)
	return r, r.Bus, task
}

// heldRunFixture is vanishedRunFixture with the pod in the phase given and the
// bus's clock exposed, so a test can let the claim's leases lapse.
func heldRunFixture(t *testing.T, podPhase corev1.PodPhase) (*ConversationReconciler, *memory.Backing, commandbus.Task) {
	t.Helper()
	backing := memory.New()
	bus := backing.Bus()
	item := state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check vacuum"}
	if _, err := convinput.Submit(context.Background(), bus, "conv-1", "i1", item); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	task, err := bus.(commandbus.KeyClaimer).ClaimKey(ctx, convinput.Queue, "conv-1", "pod-a")
	if err != nil {
		t.Fatal(err)
	}

	conv := claimTestConv("conv-1")
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{
		RunID: "run-1", DispatchedAt: metav1.NewTime(time.Now().Add(-time.Minute)),
		TaskUID: task.UID, LeaseToken: task.Lease.Token, Consumer: "pod-a",
	}
	conv.Status.RuntimePod = runtimepod.PodName("conv-1")
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: runtimepod.PodName("conv-1"), Namespace: claimTestNS},
		Status:     corev1.PodStatus{Phase: podPhase},
	}
	c := fakeClaimClientWithCore(t, conv, pod)
	ns := namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS}
	r := &ConversationReconciler{
		Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c), Namespaces: ns, Bus: bus,
	}
	return r, backing, task
}

// withRouter wires the attempt record into r, as main does.
func withRouter(r *ConversationReconciler) {
	r.Router = &chat.Router{
		Client: r.Client, Reader: r.Client, Conversations: r.Conversations, Runs: r.Runs, Namespaces: r.Namespaces, Bus: r.Bus,
	}
}

func reconcileConv1(t *testing.T, r *ConversationReconciler) {
	t.Helper()
	// A pass past the pod-exit branch may stop on wiring this fixture lacks;
	// what these tests judge is written by then.
	res, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: claimTestNS, Name: "conv-1"},
	})
	t.Logf("reconcile: %+v %v", res, err)
}

func inputIsClaimableNow(t *testing.T, bus commandbus.Bus, uid string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	next, err := bus.(commandbus.KeyClaimer).ClaimKey(ctx, convinput.Queue, "conv-1", "pod-b")
	if err != nil || next.UID != uid || next.Attempt != 2 {
		t.Fatalf("claim right after the pod vanished = %+v err=%v, want input %s as attempt 2 with no backoff", next, err, uid)
	}
}

func TestAVanishedPodReleasesItsClaimAtOnceAndRecordsTheAttempt(t *testing.T) {
	r, bus, task := vanishedRunFixture(t)
	withRouter(r)
	reconcileConv1(t, r)

	inputIsClaimableNow(t, bus, task.UID)
	runs, err := r.Runs.List(context.Background(), "conv-1")
	if err != nil || len(runs) != 1 || runs[0].Status != "failed" || runs[0].Result != "runtime pod gone, attempt 1 of 5" {
		t.Fatalf("runs = %+v err=%v, want the failed attempt with its number", runs, err)
	}
	rec, _, err := r.Conversations.Get(context.Background(), "conv-1")
	if err != nil || rec.Inflight != nil || rec.RuntimePod != "" {
		t.Fatalf("record = %+v err=%v, want the run and pod cleared", rec, err)
	}
}

func TestAVanishedPodWithNoRouterStillReleasesItsClaimAtOnce(t *testing.T) {
	r, bus, task := vanishedRunFixture(t)
	reconcileConv1(t, r)
	inputIsClaimableNow(t, bus, task.UID)
}

func TestAClosedConversationReleasesItsClaimAtOnce(t *testing.T) {
	r, bus, task := vanishedRunFixture(t)
	if err := r.failInflightClaim(context.Background(), &state.InflightRun{
		TaskUID: task.UID, LeaseToken: task.Lease.Token,
	}, "conversation closed while a run was inflight"); err != nil {
		t.Fatal(err)
	}
	inputIsClaimableNow(t, bus, task.UID)
}

func TestAVanishedPodWhoseClaimLapsedAlreadyIsNothingToDo(t *testing.T) {
	r, _, _ := vanishedRunFixture(t)
	withRouter(r)
	rec, _, err := r.Conversations.Get(context.Background(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	rec.Inflight.LeaseToken = "somebody-elses"
	if err := r.failVanishedRun(context.Background(), &rec); err != nil {
		t.Fatalf("a claim that is no longer the live one is not an error: %v", err)
	}
	if runs, _ := r.Runs.List(context.Background(), "conv-1"); len(runs) != 0 {
		t.Fatalf("nothing to record for a claim already gone, got %+v", runs)
	}
}
