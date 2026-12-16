package integration

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/controller"
)

// testConsumer builds the Signal consumer the way main.go does, over the
// API server last built by apiServer(): the same Ops, activity log, cooldown
// map and runtime config the HTTP surface was given.
func testConsumer() *controller.SignalReconciler {
	s := lastServer
	maxQueued := s.MaxQueuedConversations
	if maxQueued <= 0 {
		maxQueued = 50
	}
	return &controller.SignalReconciler{
		Client: k8sClient, Reader: k8sClient, Namespace: ns, Activity: s.Activity, Ops: s.Ops, Cooldowns: s.Cooldowns,
		Conversations: stores.Conversations, Runs: stores.Runs, Blobs: stores.Blobs,
		Signals: stores.Signals, CooldownWindows: stores.Cooldowns, Receipts: stores.Receipts,
		Runtime: s.Runtime, MaxQueued: maxQueued, Identity: "integration-replica",
		OrderRetry: time.Millisecond,
		// Shares the exact same Bus as the Server/Ops this consumer is built
		// over (design conversation-inputs-on-convoy-queues) — a route's own
		// appendInput submits to "in.conversation" on it, and a different or
		// nil Bus here is what used to panic with "no command bus configured".
		Bus: s.Bus,
	}
}

func signalNames(ctx context.Context) map[string]bool {
	var list agentopsv1alpha1.SignalList
	if err := k8sClient.List(ctx, &list, client.InNamespace(ns)); err != nil {
		panic(err)
	}
	out := map[string]bool{}
	for i := range list.Items {
		out[list.Items[i].Name] = true
	}
	return out
}

// consumeNewSignals stands in for the leader's consumer pool: it reconciles
// every Signal created since `before` until each is terminal or only waiting,
// (envtest runs no garbage collector, and every test names its own sources, so
// what a test leaves behind is inert to the others).
func consumeNewSignals(ctx context.Context, before map[string]bool) {
	var fresh []string
	for name := range signalNames(ctx) {
		if !before[name] {
			fresh = append(fresh, name)
		}
	}
	sort.Strings(fresh)
	consumer := testConsumer()
	for round := 0; round < 25; round++ {
		progressed := false
		for _, name := range fresh {
			if consumeOnce(consumer, name) {
				progressed = true
			}
		}
		if !progressed {
			return
		}
	}
}

// consumeOnce reconciles one non-terminal Signal and reports whether it moved.
func consumeOnce(consumer *controller.SignalReconciler, name string) bool {
	key := types.NamespacedName{Namespace: ns, Name: name}
	var sig agentopsv1alpha1.Signal
	if err := k8sClient.Get(context.Background(), key, &sig); err != nil {
		return false
	}
	switch sig.Status.Phase {
	case agentopsv1alpha1.SignalRouted, agentopsv1alpha1.SignalDropped, agentopsv1alpha1.SignalFailed:
		return false
	}
	rv := sig.ResourceVersion
	if _, err := consumer.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		panic(fmt.Sprintf("consume %s: %v", name, err))
	}
	return k8sClient.Get(context.Background(), key, &sig) == nil && sig.ResourceVersion != rv
}

// inputText is the message an input carries: inline, or — for everything the
// consumer routes — read from the ConversationInput the queue entry cites.
func inputText(t *testing.T, in agentopsv1alpha1.InputItem) string {
	t.Helper()
	if in.PayloadRef == nil {
		return in.Payload
	}
	var ci agentopsv1alpha1.ConversationInput
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: in.PayloadRef.Name}, &ci); err != nil {
		t.Fatalf("read input %s: %v", in.PayloadRef.Name, err)
	}
	return ci.Spec.Payload
}

// inputSender is who typed an input, from whichever lane carried it.
func inputSender(t *testing.T, in agentopsv1alpha1.InputItem) string {
	t.Helper()
	if in.PayloadRef == nil {
		return in.OriginSender(nil)
	}
	var ci agentopsv1alpha1.ConversationInput
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: in.PayloadRef.Name}, &ci); err != nil {
		t.Fatalf("read input %s: %v", in.PayloadRef.Name, err)
	}
	return in.OriginSender(ci.Spec.Labels)
}

// droppedForCooldown counts the stored Signals of one initiationId the
// consumer dropped as inside the source's cooldown.
func droppedForCooldown(t *testing.T, initiationID string) int {
	t.Helper()
	var list agentopsv1alpha1.SignalList
	if err := k8sClient.List(context.Background(), &list, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	n := 0
	for i := range list.Items {
		s := &list.Items[i]
		if s.Spec.InitiationID == initiationID && s.Status.Phase == agentopsv1alpha1.SignalDropped &&
			s.Status.Reason == agentopsv1alpha1.SignalDropCooldown {
			n++
		}
	}
	return n
}
