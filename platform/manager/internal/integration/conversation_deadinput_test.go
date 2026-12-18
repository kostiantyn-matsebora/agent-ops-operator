package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// An input whose holder vanished without a word — the connection dropped, no
// renewal, no failure report, and the pod still running so no pod-gone event —
// dead-letters on the bus by itself after the family's last attempt. The
// conversation reconciler is the only one left to notice (design
// conversation-inputs-on-convoy-queues, D6: never dropped silently): it records
// the final failed run, tells the bound channel once however many passes run,
// frees the conversation and leaves it open.
func TestAnInputThatDiedOfLapsedLeasesIsRecordedAndAnnouncedOnce(t *testing.T) {
	clearRuntimePods(t)
	mkProfile(t, "prof-dead")
	mkChannel(t, "chan-dead", "tg-dead")

	conv := &agentopsv1alpha1.Conversation{}
	conv.Name, conv.Namespace = "dead-input", ns
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-dead"}
	conv.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "chan-dead"}}
	conv.Spec.Title = "dead-input"
	if err := k8sClient.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupConversation(t, "dead-input") })

	// The reconciler gets a bus of its own, so the test can move its clock.
	backing := memory.New()
	bus := backing.Bus()
	item := state.InputItem{ID: "i1", Type: state.InputTask, Payload: "water the plants"}
	if _, err := convinput.Submit(context.Background(), bus, "dead-input", "i1", item); err != nil {
		t.Fatal(err)
	}
	var held commandbus.Task
	for attempt := 1; attempt <= 5; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		task, err := bus.(commandbus.KeyClaimer).ClaimKey(ctx, convinput.Queue, "dead-input", "pod-a")
		cancel()
		if err != nil {
			t.Fatalf("claim attempt %d: %v", attempt, err)
		}
		held = task
		backing.Advance(backing.LeaseDuration() + time.Second) // pod-a never renews
	}
	var live agentopsv1alpha1.Conversation
	key := types.NamespacedName{Namespace: ns, Name: "dead-input"}
	if err := k8sClient.Get(context.Background(), key, &live); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(live.DeepCopy())
	live.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: "chan-dead", ThreadID: "42"}}
	live.Status.Inflight = &agentopsv1alpha1.InflightRun{
		RunID: "run-1", DispatchedAt: live.CreationTimestamp, TaskUID: held.UID, LeaseToken: held.Lease.Token, Consumer: "pod-a",
	}
	if err := k8sClient.Status().Patch(context.Background(), &live, patch); err != nil {
		t.Fatal(err)
	}

	ops := &chat.OpQueue{Conversations: stores.Conversations, Runs: stores.Runs, Registry: chat.NewRegistry(), Bus: bus}
	rc := reconcilerWithCap(ops, 100)
	rc.Bus = bus
	rc.Router = &chat.Router{
		Client: k8sClient, Reader: k8sClient, Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs,
		Namespaces: namespace.Namespaces{Control: ns, Conversations: ns}, Ops: ops, Bus: bus,
	}
	for pass := 1; pass <= 3; pass++ {
		reconcileWith(t, rc, "dead-input")
	}

	runs, err := stores.Runs.List(context.Background(), "dead-input")
	if err != nil || len(runs) != 1 || runs[0].Status != "failed" ||
		runs[0].Result != "not run: run lost on every one of 5 attempts" ||
		len(runs[0].Inputs) != 1 || runs[0].Inputs[0].Text != "water the plants" {
		t.Fatalf("runs = %+v err=%v, want ONE final failed run keeping the input across three passes", runs, err)
	}
	got := getConv(t, "dead-input")
	if got.Status.Inflight != nil && got.Status.Inflight.TaskUID == held.UID {
		t.Fatalf("inflight = %+v, want the dead input's run cleared", got.Status.Inflight)
	}
	if got.Status.Phase == agentopsv1alpha1.ConversationPhase(state.PhaseClosed) {
		t.Fatal("the conversation was closed, want it left open for a reply")
	}
	notices := 0
	waiting, err := bus.Peek(context.Background(), commandbus.OutQueue("chan-dead"), 50)
	if err != nil {
		t.Fatal(err)
	}
	for i := range waiting {
		if strings.Contains(string(waiting[i].Payload), "could not be processed") {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("want exactly one notice queued for the bound channel across three passes, got %d of %d queued", notices, len(waiting))
	}
}
