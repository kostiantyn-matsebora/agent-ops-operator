package reconcilers

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

func coordinatorMap(t *testing.T) func(ctx context.Context, c client.Reader, ns string) []string {
	t.Helper()
	return func(ctx context.Context, c client.Reader, ns string) []string {
		fn := RequeueAllIn(c, func() client.ObjectList { return &agentopsv1alpha1.CoordinatorList{} })
		reqs := fn(ctx, &agentopsv1alpha1.Channel{ObjectMeta: metav1.ObjectMeta{Namespace: ns}})
		if reqs == nil {
			return nil
		}
		names := make([]string, 0, len(reqs))
		for _, req := range reqs {
			names = append(names, req.Namespace+"/"+req.Name)
		}
		return names
	}
}

func clientOver(t *testing.T, scheme *runtime.Scheme, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func coordinatorScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

// RequeueAllIn lists every holder in the object's namespace, and only that
// namespace — the requeue-all mapping fans out per-namespace, never
// cluster-wide.
func TestRequeueAllInListsOnlyTheNamespace(t *testing.T) {
	inNS := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co-a", Namespace: "ns-a"}}
	otherNS := &agentopsv1alpha1.Coordinator{ObjectMeta: metav1.ObjectMeta{Name: "co-b", Namespace: "ns-b"}}
	c := clientOver(t, coordinatorScheme(t), inNS, otherNS)

	got := coordinatorMap(t)(context.Background(), c, "ns-a")
	if len(got) != 1 || got[0] != "ns-a/co-a" {
		t.Fatalf("expected exactly co-a/ns-a, got %v", got)
	}
}

// A namespace with no holders requeues nothing.
func TestRequeueAllInEmptyNamespace(t *testing.T) {
	c := clientOver(t, coordinatorScheme(t))
	if got := coordinatorMap(t)(context.Background(), c, "ns-empty"); len(got) != 0 {
		t.Fatalf("expected no requests, got %v", got)
	}
}

// A List that cannot resolve the kind fails quietly: no panic, no requests, so
// a mapping event that hits it drops the reconcile rather than crashing the
// manager.
func TestRequeueAllInListErrorReturnsNil(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).Build()
	if got := coordinatorMap(t)(context.Background(), c, "ns-a"); got != nil {
		t.Fatalf("expected nil requests when List fails, got %v", got)
	}
}
