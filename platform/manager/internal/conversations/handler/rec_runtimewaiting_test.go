package handler

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	runtimescontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
)

// guardTestConversationRecord is the minimal record emitRuntimeWaiting reads
// (only Name) — enough to exercise the reason guard without the full
// classification/reconcile machinery the other cases here go through.
func guardTestConversationRecord(name string) *state.ConversationRecord {
	return &state.ConversationRecord{Name: name}
}

// testWorkerContainer is the stable worker container name a built pod always
// carries (runtimes domain.WorkerContainerName) — spelled once here because
// conversations/handler may not import runtimes/domain (layering.md), only
// its contract.
const testWorkerContainer = "worker"

// runtimeWaitingPod builds a fresh, non-overdue pod for conv, so settleRuntimePod
// neither reaps it outright nor treats it as overdue — isolating the
// runtime.waiting read from the reap decision it runs ahead of.
func runtimeWaitingPod(conv string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              kernel.PodName(conv),
			Namespace:         claimTestNS,
			CreationTimestamp: metav1.Now(),
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
}

func unschedulablePod(conv string) *corev1.Pod {
	pod := runtimeWaitingPod(conv)
	pod.Status.Conditions = []corev1.PodCondition{{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
		Reason: "Unschedulable", Message: "0/3 nodes are available",
	}}
	return pod
}

func imageUnavailablePod(conv string) *corev1.Pod {
	pod := runtimeWaitingPod(conv)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: testWorkerContainer,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
			Reason: "ImagePullBackOff", Message: "rate limited",
		}},
	}}
	return pod
}

func initContainerFailedPod(conv string) *corev1.Pod {
	pod := runtimeWaitingPod(conv)
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{
		Name: "workspace-sync",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 1, Message: `repository "infra": clone failed`,
		}},
	}}
	return pod
}

func volumeUnavailablePod(conv string) *corev1.Pod {
	pod := runtimeWaitingPod(conv)
	pod.Status.Conditions = []corev1.PodCondition{
		{Type: corev1.PodScheduled, Status: corev1.ConditionTrue},
		{Type: corev1.PodReadyToStartContainers, Status: corev1.ConditionFalse,
			Reason: "ContainerCreating", Message: "unable to attach or mount volumes"},
	}
	return pod
}

// ordinaryBootPod has not started and classifies no specific reason at all —
// ClassifyStuckPod's generic ReasonNotStarted catch-all.
func ordinaryBootPod(conv string) *corev1.Pod {
	return runtimeWaitingPod(conv)
}

// runtimeWaitingFixture wires a reconciler and its conversation+pod through
// the real runtimes module (claimPeers), so settleRuntimePod exercises the
// actual ClassifyPod query, not a stand-in.
func runtimeWaitingFixture(t *testing.T, convName string, pod *corev1.Pod) (*ConversationReconciler, *corev1.Pod) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	conv := claimTestConv(convName)
	assignRuntimeUIDs([]runtime.Object{conv, pod})
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithRuntimeObjects(conv, pod).Build()

	r := claimPeers(t, &ConversationReconciler{
		Client:        c,
		Conversations: claimStore(c),
		Runs:          claimRunsCollection(c),
		Namespaces:    kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Activity:      activity.New(50),
	})
	return r, pod
}

// mutateRuntimeWaitingPod re-fetches conv's pod (its ResourceVersion is the
// fake client's, never the fixture's original in-memory copy), applies
// mutate, and writes the STATUS back through the status subresource — Pod
// is one of the fake client's built-in status-subresource kinds, so a plain
// Update silently keeps the old status, exactly as a real apiserver would.
func mutateRuntimeWaitingPod(t *testing.T, r *ConversationReconciler, convName string, mutate func(*corev1.Pod)) {
	t.Helper()
	ctx := context.Background()
	var pod corev1.Pod
	key := types.NamespacedName{Namespace: claimTestNS, Name: kernel.PodName(convName)}
	if err := r.Get(ctx, key, &pod); err != nil {
		t.Fatalf("get pod %s: %v", key, err)
	}
	mutate(&pod)
	if err := r.Status().Update(ctx, &pod); err != nil {
		t.Fatalf("update pod %s status: %v", key, err)
	}
}

// runtimeWaitingEvents filters the reconciler's activity log down to
// runtime.waiting hops.
func runtimeWaitingEvents(r *ConversationReconciler) []activity.Event {
	events, _ := r.Activity.Since("", 0)
	var out []activity.Event
	for i := range events {
		if events[i].Kind == activity.KindRuntimeWaiting {
			out = append(out, events[i])
		}
	}
	return out
}

// TestRuntimeWaitingEmitsOnceEachSpecificReason covers the four specific
// start-blocker reasons: the first reconcile against a stuck pod emits one
// runtime.waiting event, and repeating the SAME reason over several more
// reconciles never emits a second one (activity-telemetry spec: "the same
// reason does not repeat").
func TestRuntimeWaitingEmitsOnceEachSpecificReason(t *testing.T) {
	cases := []struct {
		name       string
		pod        func(string) *corev1.Pod
		wantReason string
	}{
		{"unschedulable", unschedulablePod, runtimescontract.ReasonUnschedulable},
		{"image unavailable", imageUnavailablePod, runtimescontract.ReasonImageUnavailable},
		{"init container failed", initContainerFailedPod, runtimescontract.ReasonInitContainerFailed},
		{"volume unavailable", volumeUnavailablePod, runtimescontract.ReasonVolumeUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			convName := "conv-" + tc.name
			r, _ := runtimeWaitingFixture(t, convName, tc.pod(convName))
			rec := claimRec(t, r.Conversations, convName)

			for i := 0; i < 3; i++ {
				if _, err := r.settleRuntimePod(context.Background(), rec); err != nil {
					t.Fatalf("settleRuntimePod pass %d: %v", i, err)
				}
			}

			got := runtimeWaitingEvents(r)
			if len(got) != 1 {
				t.Fatalf("want exactly one runtime.waiting across 3 reconciles, got %d: %+v", len(got), got)
			}
			e := got[0]
			if e.Status != activity.StatusOK {
				t.Fatalf("status = %q, want StatusOK", e.Status)
			}
			if e.Conversation != convName {
				t.Fatalf("conversation = %q, want %q", e.Conversation, convName)
			}
			if e.From == nil || e.From.Kind != activity.NodeConversation || e.From.Name != convName {
				t.Fatalf("from = %+v, want the conversation node", e.From)
			}
			if e.To == nil || e.To.Kind != activity.NodeRuntime {
				t.Fatalf("to = %+v, want a runtime node", e.To)
			}
			if !strings.HasPrefix(e.Detail, tc.wantReason+": ") {
				t.Fatalf("detail = %q, want it to start with %q", e.Detail, tc.wantReason+": ")
			}
		})
	}
}

// TestRuntimeWaitingReasonChangeEmitsAgain covers the spec's "a reason change
// emits again" scenario: unschedulable -> image unavailable produces two
// distinct hops, not one.
func TestRuntimeWaitingReasonChangeEmitsAgain(t *testing.T) {
	const convName = "conv-reason-change"
	r, _ := runtimeWaitingFixture(t, convName, unschedulablePod(convName))
	rec := claimRec(t, r.Conversations, convName)
	ctx := context.Background()

	if _, err := r.settleRuntimePod(ctx, rec); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	// The same pod, now failing on its image instead — e.g. the scheduler
	// placed it and the image pull then stalled.
	mutateRuntimeWaitingPod(t, r, convName, func(pod *corev1.Pod) {
		pod.Status.Conditions = nil
		pod.Status.ContainerStatuses = imageUnavailablePod(convName).Status.ContainerStatuses
	})

	if _, err := r.settleRuntimePod(ctx, rec); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}

	got := runtimeWaitingEvents(r)
	if len(got) != 2 {
		t.Fatalf("want two runtime.waiting events across the reason change, got %d: %+v", len(got), got)
	}
	if !strings.HasPrefix(got[0].Detail, runtimescontract.ReasonUnschedulable+": ") {
		t.Fatalf("first event detail = %q, want it to start with the unschedulable reason", got[0].Detail)
	}
	if !strings.HasPrefix(got[1].Detail, runtimescontract.ReasonImageUnavailable+": ") {
		t.Fatalf("second event detail = %q, want it to start with the image-unavailable reason", got[1].Detail)
	}
}

// TestRuntimeWaitingOrdinaryBootEmitsNothing covers the spec's "an ordinary
// boot emits nothing extra" scenario: ClassifyStuckPod's generic
// ReasonNotStarted catch-all must never surface as a hop.
func TestRuntimeWaitingOrdinaryBootEmitsNothing(t *testing.T) {
	const convName = "conv-ordinary-boot"
	r, _ := runtimeWaitingFixture(t, convName, ordinaryBootPod(convName))
	rec := claimRec(t, r.Conversations, convName)

	if _, err := r.settleRuntimePod(context.Background(), rec); err != nil {
		t.Fatal(err)
	}

	if got := runtimeWaitingEvents(r); len(got) != 0 {
		t.Fatalf("want no runtime.waiting for an ordinary, not-yet-started pod, got %+v", got)
	}
}

// TestRuntimeWaitingNeverEmitsForNotStartedOrEmptyReason is the direct,
// classification-independent guard on emitRuntimeWaiting itself: whatever
// reaches it, only the four specific reasons may pass.
func TestRuntimeWaitingNeverEmitsForNotStartedOrEmptyReason(t *testing.T) {
	cases := []struct {
		name   string
		reason string
	}{
		{"the generic catch-all", "NotStarted"},
		{"an empty reason", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &ConversationReconciler{Activity: activity.New(10)}
			rec := guardTestConversationRecord("conv-guard")
			r.emitRuntimeWaiting(rec, "pod-guard", runtimescontract.StartFailure{Reason: tc.reason, Message: "whatever"})
			if got := runtimeWaitingEvents(r); len(got) != 0 {
				t.Fatalf("reason %q must never emit, got %+v", tc.reason, got)
			}
		})
	}
}

// TestRuntimeWaitingDedupClearedOnStartAndReap covers task 1.3's third
// assertion directly against the dedup map: the entry is gone once the pod
// starts, and gone once it is reaped — either way a REPLACEMENT pod (or the
// same pod recovering) reports its own reasons fresh.
func TestRuntimeWaitingDedupClearedOnStartAndReap(t *testing.T) {
	t.Run("cleared on start", func(t *testing.T) {
		const convName = "conv-clear-on-start"
		r, _ := runtimeWaitingFixture(t, convName, volumeUnavailablePod(convName))
		rec := claimRec(t, r.Conversations, convName)
		ctx := context.Background()

		if _, err := r.settleRuntimePod(ctx, rec); err != nil {
			t.Fatal(err)
		}
		podName := kernel.PodName(convName)
		if _, ok := r.runtimeWaitSeen.Load(podName); !ok {
			t.Fatal("want a dedup entry recorded after the first stuck reconcile")
		}

		mutateRuntimeWaitingPod(t, r, convName, func(pod *corev1.Pod) {
			pod.Status.Phase = corev1.PodRunning
			pod.Status.Conditions = nil
		})
		if _, err := r.settleRuntimePod(ctx, rec); err != nil {
			t.Fatal(err)
		}
		if _, ok := r.runtimeWaitSeen.Load(podName); ok {
			t.Fatal("want the dedup entry gone once the pod started")
		}
	})

	t.Run("cleared on reap", func(t *testing.T) {
		const convName = "conv-clear-on-reap"
		// Phase Failed with no worker container status at all: the outright-
		// failure reap path (reapEndedPod's first branch), which runs in the
		// SAME reconcile the reason is first read.
		pod := initContainerFailedPod(convName)
		pod.Status.Phase = corev1.PodFailed
		r, _ := runtimeWaitingFixture(t, convName, pod)
		rec := claimRec(t, r.Conversations, convName)
		ctx := context.Background()

		if _, err := r.settleRuntimePod(ctx, rec); err != nil {
			t.Fatal(err)
		}
		if got := runtimeWaitingEvents(r); len(got) != 1 {
			t.Fatalf("want one runtime.waiting the tick the pod fails outright, got %+v", got)
		}
		podName := kernel.PodName(convName)
		if _, ok := r.runtimeWaitSeen.Load(podName); ok {
			t.Fatal("want the dedup entry gone once the pod was reaped")
		}

		// A replacement pod, same name, same reason: reports fresh rather
		// than staying suppressed by the reaped predecessor's history.
		replacement := initContainerFailedPod(convName)
		replacement.Status.Phase = corev1.PodPending
		if err := r.Create(ctx, replacement); err != nil {
			t.Fatalf("create replacement pod: %v", err)
		}
		if _, err := r.settleRuntimePod(ctx, rec); err != nil {
			t.Fatal(err)
		}
		if got := runtimeWaitingEvents(r); len(got) != 2 {
			t.Fatalf("want a second runtime.waiting for the replacement pod, got %+v", got)
		}
	})
}
