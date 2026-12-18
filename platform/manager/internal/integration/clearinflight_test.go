package integration

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// clearInflight releases the current run and queues another input, so a test
// can dispatch a second work unit from the same conversation. The previous
// claim is settled on the bus (task 3.3), never just cleared off the
// record — a convoy queue hands over one message per key at a time, so an
// unsettled claim would leave the new input unclaimable regardless of
// clearing conv.Status.Inflight.
func clearInflight(t *testing.T, name string) {
	t.Helper()
	ctx := context.Background()
	var conv agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &conv); err != nil {
		t.Fatal(err)
	}
	if inf := conv.Status.Inflight; inf != nil && inf.TaskUID != "" && lastServer != nil && lastServer.Bus != nil {
		// The status carries no lease token: read the claim's from the bus.
		task, err := lastServer.Bus.GetTask(ctx, inf.TaskUID)
		if err != nil || task.Lease == nil {
			t.Fatalf("read previous claim for %s: %v (task %+v)", name, err, task)
		}
		if err := lastServer.Bus.Settle(ctx, inf.TaskUID, task.Lease.Token); err != nil {
			t.Fatalf("settle previous claim for %s: %v", name, err)
		}
	}
	patch := client.MergeFrom(conv.DeepCopy())
	conv.Status.Inflight = nil
	if err := k8sClient.Status().Patch(ctx, &conv, patch); err != nil {
		t.Fatal(err)
	}
	spec := client.MergeFrom(conv.DeepCopy())
	seed := agentopsv1alpha1.InputItem{ID: "again-" + name, Type: agentopsv1alpha1.InputTask, Payload: "again"}
	conv.Spec.Inputs = append(conv.Spec.Inputs, seed) //nolint:staticcheck // fixture seeds the legacy field, release N's own dual-read path (D11)
	if err := k8sClient.Patch(ctx, &conv, spec); err != nil {
		t.Fatal(err)
	}
	if lastServer != nil && lastServer.Bus != nil {
		submitItem(t, lastServer, name, seed)
	}
}
