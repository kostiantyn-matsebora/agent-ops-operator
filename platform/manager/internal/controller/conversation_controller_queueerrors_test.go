package controller

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// errQueueErrorsBoom is the deliberate failure every fake Bus wrapper below
// reports, standing in for a bus outage.
var errQueueErrorsBoom = errors.New("boom")

// fakeClaimClientWithCore is fakeClaimClient widened with corev1 — needed by
// any test whose reconcile path lists or gets Pods/ConfigMaps
// (releaseWorkload), which fakeClaimClient's own narrower scheme does not
// register.
func fakeClaimClientWithCore(t *testing.T, objs ...runtime.Object) client.WithWatch {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	assignUIDs(objs)
	return fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithRuntimeObjects(objs...).Build()
}

// peekFailingBus fails every Peek — the call convinput.Pending/Waiting make
// — forwarding everything else to the real bus it wraps.
type peekFailingBus struct{ commandbus.Bus }

func (peekFailingBus) Peek(context.Context, commandbus.Queue, int) ([]commandbus.Task, error) {
	return nil, errQueueErrorsBoom
}

// failFailingBus fails every Fail call with a fixed error, forwarding
// everything else — Claim, Settle, Peek, Purge — to the real bus it wraps.
type failFailingBus struct{ commandbus.Bus }

func (failFailingBus) Fail(context.Context, string, string, commandbus.ErrorCode, string) error {
	return errQueueErrorsBoom
}

// leaseLostFailingBus is failFailingBus's sibling: Fail reports
// commandbus.ErrLeaseLost specifically, the race failInflightClaim's own
// doc comment says is not an error here.
type leaseLostFailingBus struct{ commandbus.Bus }

func (leaseLostFailingBus) Fail(context.Context, string, string, commandbus.ErrorCode, string) error {
	return commandbus.ErrLeaseLost
}

// purgeFailingBus fails every Purge call, forwarding everything else.
type purgeFailingBus struct{ commandbus.Bus }

func (purgeFailingBus) Purge(context.Context, commandbus.Queue, commandbus.Key) error {
	return errQueueErrorsBoom
}

// TestReconcileReturnsAnErrorWhenCheckingQueuedInputsFails covers reconcile's
// own propagation of convinput.Pending's error (design
// conversation-inputs-on-convoy-queues): a bus outage while checking the
// queue for a pending head-of-key input must fail the pass loudly, not be
// swallowed and read as "nothing waiting".
func TestReconcileReturnsAnErrorWhenCheckingQueuedInputsFails(t *testing.T) {
	conv := claimTestConv("conv-1")
	c := fakeClaimClient(t, conv).Build()
	r := &ConversationReconciler{
		Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c),
		Namespaces: namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Bus:        peekFailingBus{memory.Open()},
	}

	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: claimTestNS, Name: "conv-1"},
	})
	if err == nil {
		t.Fatal("want an error when the bus cannot be read for pending inputs")
	}
	if !strings.Contains(err.Error(), "check queued inputs") {
		t.Fatalf("err = %v, want it naming the queued-inputs check", err)
	}
}

// TestReconcilePropagatesAFailInflightClaimErrorWhenThePodExitedMidRun
// covers the pod-exited branch's own failInflightClaim error propagation
// (design D4/D6, task 3.4): a pod that is gone with a run still inflight
// must fail that run's claim so the bus redelivers it promptly, and a
// failure to do so must stop the pass rather than silently clear Inflight
// with the claim left stranded Running for the family's own ack wait.
func TestReconcilePropagatesAFailInflightClaimErrorWhenThePodExitedMidRun(t *testing.T) {
	conv := claimTestConv("conv-1")
	now := metav1.NewTime(time.Now())
	bus := memory.Open()
	task := claimInputAs(t, bus, "conv-1", "pod-a")
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "run-1", DispatchedAt: now, TaskUID: task.UID, Consumer: "pod-a"}
	conv.Status.RuntimePod = runtimepod.PodName("conv-1")
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: runtimepod.PodName("conv-1"), Namespace: claimTestNS},
		Status:     corev1.PodStatus{Phase: corev1.PodSucceeded},
	}
	c := fakeClaimClientWithCore(t, conv, pod)
	r := &ConversationReconciler{
		Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c),
		Namespaces: namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Bus:        failFailingBus{bus},
	}

	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: claimTestNS, Name: "conv-1"},
	})
	if err == nil {
		t.Fatal("want the Fail failure to propagate rather than be swallowed")
	}
	if !errors.Is(err, errQueueErrorsBoom) {
		t.Fatalf("err = %v, want it wrapping the bus's own Fail failure", err)
	}
}

// TestReconcileClosedPropagatesAFailInflightClaimError is reconcileClosed's
// own version of the same guard (task 3.4's second call site): a run still
// inflight when /close landed must have its claim failed too, and a failure
// to do so must stop the pass.
func TestReconcileClosedPropagatesAFailInflightClaimError(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	bus := memory.Open()
	task := claimInputAs(t, bus, "conv-1", "pod-a")
	conv.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "run-1", TaskUID: task.UID, Consumer: "pod-a"}
	c := fakeClaimClientWithCore(t, conv)
	r := &ConversationReconciler{
		Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c),
		Namespaces: namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Bus:        failFailingBus{bus},
	}

	rec := claimRec(t, r.Conversations, "conv-1")
	_, err := r.reconcileClosed(context.Background(), rec)
	if err == nil {
		t.Fatal("want the Fail failure to propagate")
	}
	if !errors.Is(err, errQueueErrorsBoom) {
		t.Fatalf("err = %v, want it wrapping the bus's own Fail failure", err)
	}
}

// TestFinalizeClosePropagatesAPurgeError covers finalizeClose's own purge of
// the conversation's convoy queue key (design D5): a conversation deletion
// must not report the finalizer released while its waiting inputs are still
// on the bus, so a Purge failure must stop the pass.
func TestFinalizeClosePropagatesAPurgeError(t *testing.T) {
	conv := claimTestConv("conv-1")
	conv.Finalizers = []string{FinalizerCloseTopics}
	c := fakeClaimClientWithCore(t, conv)
	// DeletionRequestedAt is derived purely from the object's own
	// DeletionTimestamp (kube/mapping.go) — the realistic way to set it is
	// to delete an object the finalizer above still holds back.
	if err := c.Delete(context.Background(), conv); err != nil {
		t.Fatalf("mark for deletion: %v", err)
	}
	r := &ConversationReconciler{
		Client: c, Conversations: claimStore(c), Runs: claimRunsCollection(c),
		Namespaces: namespace.Namespaces{Control: claimTestNS, Conversations: claimTestNS},
		Bus:        purgeFailingBus{memory.Open()},
	}

	rec := claimRec(t, r.Conversations, "conv-1")
	if rec.DeletionRequestedAt == nil {
		t.Fatal("fixture setup: the record must carry a deletion timestamp")
	}
	_, err := r.finalizeClose(context.Background(), rec)
	if err == nil {
		t.Fatal("want the Purge failure to propagate")
	}
	if !strings.Contains(err.Error(), "purge queued inputs") {
		t.Fatalf("err = %v, want it naming the purge step", err)
	}
}

// TestFailInflightClaimWrapsAFailureButTreatsLeaseLostAsNoError pins
// failInflightClaim's own contract (design D4/D6): a genuine bus failure is
// wrapped and returned, but ErrLeaseLost — the claim was already settled or
// failed by a genuine, racing completion report — is not an error here,
// exactly as httpapi's own settleClaim treats it.
func TestFailInflightClaimWrapsAFailureButTreatsLeaseLostAsNoError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wrap    func(commandbus.Bus) commandbus.Bus
		wantErr bool
	}{
		{"a generic failure is wrapped and returned", func(b commandbus.Bus) commandbus.Bus { return failFailingBus{b} }, true},
		{"ErrLeaseLost is not an error here", func(b commandbus.Bus) commandbus.Bus { return leaseLostFailingBus{b} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The record carries no lease token (kube backend): the claim's is
			// resolved from a real claim on the bus before Fail is called.
			bus := memory.Open()
			task := claimInputAs(t, bus, "conv-1", "pod-a")
			inf := &state.InflightRun{RunID: "run-1", TaskUID: task.UID, Consumer: "pod-a"}
			r := &ConversationReconciler{Bus: tc.wrap(bus)}
			err := r.failInflightClaim(context.Background(), inf, "test detail")
			if tc.wantErr && err == nil {
				t.Fatal("want an error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("want no error, got %v", err)
			}
		})
	}
}

// claimInputAs submits one input on conversation's key and claims it as
// consumer, returning the claimed task.
func claimInputAs(t *testing.T, bus commandbus.Bus, conversation, consumer string) commandbus.Task {
	t.Helper()
	item := state.InputItem{ID: "i1", Type: state.InputTask, Payload: "work"}
	if _, err := convinput.Submit(context.Background(), bus, conversation, "i1", item); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	task, err := bus.(commandbus.KeyClaimer).ClaimKey(ctx, convinput.Queue, commandbus.Key(conversation), consumer)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

// TestLastActivityReadsTheRunsOwnInputReceivedAt covers the live-queue path
// lastActivity now takes (design conversation-inputs-on-convoy-queues,
// D4/D11): with nothing left on conv.Inputs to read, a recorded run's own
// Inputs[].ReceivedAt is the one place a settled input's arrival survives,
// and it must still move autoClose's idle clock.
func TestLastActivityReadsTheRunsOwnInputReceivedAt(t *testing.T) {
	created := time.Now().Add(-time.Hour)
	received := time.Now().Add(-time.Minute)
	conv := &state.ConversationRecord{Name: "conv-1", CreatedAt: created}
	runs := []state.Run{{
		RunID: "run-1",
		Inputs: []state.RecordedInput{
			{ID: "i1", ReceivedAt: &received},
		},
	}}

	got := lastActivity(conv, runs)
	if !got.Equal(received) {
		t.Fatalf("lastActivity = %v, want the run's own input ReceivedAt %v", got, received)
	}
}
