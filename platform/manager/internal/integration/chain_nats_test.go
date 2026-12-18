package integration

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// chainFixture is the three-level tree the nested chain tests run: a root
// Coordinator whose one agent is a nested Coordinator, whose one agent is a
// plain capability.
type chainFixture struct {
	root *state.ConversationRecord
}

const (
	chainOuter = "co-chain-outer"
	chainInner = "co-chain-inner"
)

func mkChainFixture(t *testing.T, h *chainHarness) chainFixture {
	t.Helper()
	mkProfile(t, "prof-chain")
	mkRuntime(t, "chain-rt", "example/agent:chain", "")
	mkCapability(t, "cap-chain-leaf", "prof-chain")
	reconcileCapability(t, "cap-chain-leaf")

	mkCoordinator(t, chainInner, nil, nil, "prof-chain", nil)
	inner := reconcileCoordinator(t, chainInner)
	inner.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name: "leaf", Description: "does the leaf work",
		CapabilityRef: &agentopsv1alpha1.ObjectRef{Name: "cap-chain-leaf"},
	}}
	if err := k8sClient.Update(context.Background(), inner); err != nil {
		t.Fatal(err)
	}
	reconcileCoordinator(t, chainInner)

	mkCoordinator(t, chainOuter, nil, nil, "prof-chain", nil)
	outer := reconcileCoordinator(t, chainOuter)
	outer.Spec.Agents = []agentopsv1alpha1.CoordinatorAgentEntry{{
		Name: "sub", Description: "delegates to the inner coordinator",
		CoordinatorRef: &agentopsv1alpha1.ObjectRef{Name: chainInner},
	}}
	if err := k8sClient.Update(context.Background(), outer); err != nil {
		t.Fatal(err)
	}
	reconcileCoordinator(t, chainOuter)

	const rootName = "chain-root"
	if _, _, err := stores.Conversations.Create(context.Background(), state.Key(rootName), state.ConversationRecord{
		Name: rootName, ProfileRef: "prof-chain", CoordinatorRef: chainOuter, RuntimeRef: "chain-rt",
	}); err != nil {
		t.Fatalf("create the root conversation: %v", err)
	}
	root := h.get(rootName)
	submitItem(t, h.srv, root.Name, agentopsv1alpha1.InputItem{ID: "chain-seed", Type: agentopsv1alpha1.InputTask, Payload: "start the chain"})
	return chainFixture{root: root}
}

// runOnce plays one pod of conv through one run: it claims the unit, runs act
// (which may invoke), reports `result`, and lets the pod exit. It returns the
// pod it used, whose UID the next level compares against.
func (h *chainHarness) runOnce(conv string, previous types.UID, act func(c *state.ConversationRecord), result string) *corev1.Pod {
	h.t.Helper()
	pod := h.awaitNewPod(conv, previous)
	c := h.get(conv)
	unit := h.claim(c, pod)
	if act != nil {
		act(c)
	}
	h.done(c, unit, result)
	h.exitPod(conv)
	return pod
}

// TestNestedCoordinatorChainWakesEveryParentWithANewPod is task 5.3: root
// Coordinator -> nested Coordinator member -> plain member, every pod exits
// after its run, and each result must reach its parent as a NEW pod, until the
// chain ends at the root. Real NATS bus, real conversation reconciler woken by
// the record feed and pod events.
func TestNestedCoordinatorChainWakesEveryParentWithANewPod(t *testing.T) {
	for _, backend := range []stateBackend{stateNats, stateKube} {
		t.Run(string(backend), func(t *testing.T) { runNestedChain(t, backend) })
	}
}

func runNestedChain(t *testing.T, backend stateBackend) {
	t.Helper()
	h := startChain(t, backend)
	fx := mkChainFixture(t, h)

	var inner, leaf string
	rootPod := h.runOnce(fx.root.Name, "", func(c *state.ConversationRecord) {
		inner = h.invoke(chainOuter, c, "sub", "look into it")
	}, "delegated to the inner coordinator")

	innerPod := h.runOnce(inner, "", func(c *state.ConversationRecord) {
		leaf = h.invoke(chainInner, c, "leaf", "do the leaf work")
	}, "delegated to the leaf")

	// The inner coordinator's first run is itself a member result: it wakes
	// the root with a NEW pod.
	rootPod2 := h.awaitNewPod(fx.root.Name, rootPod.UID)
	rootConv := h.get(fx.root.Name)
	unit := h.claim(rootConv, rootPod2)
	if !strings.Contains(unit.PromptText, "delegated to the leaf") {
		t.Fatalf("the root's second run must carry the inner coordinator's first result, got %q", unit.PromptText)
	}
	h.done(rootConv, unit, "waiting for the member")
	h.exitPod(fx.root.Name)

	h.runOnce(leaf, "", nil, "leaf result")

	// The leaf's result must wake the inner coordinator with a NEW pod.
	innerPod2 := h.awaitNewPod(inner, innerPod.UID)
	innerConv := h.get(inner)
	unit = h.claim(innerConv, innerPod2)
	if !strings.Contains(unit.PromptText, "leaf result") {
		t.Fatalf("the inner coordinator's new run must carry the leaf's result, got %q", unit.PromptText)
	}
	h.done(innerConv, unit, "inner final")
	h.exitPod(inner)

	// And its final result must wake the ROOT once more. The root's second run
	// ended without a move, so the manager may first hand it a corrective
	// input (move-per-turn): every wake is a NEW pod, and the chain is over
	// once the inner coordinator's final result has been delivered.
	prev := rootPod2
	for delivered := false; !delivered; {
		next := h.awaitNewPod(fx.root.Name, prev.UID)
		rootConv = h.get(fx.root.Name)
		unit = h.claim(rootConv, next)
		delivered = strings.Contains(unit.PromptText, "inner final")
		h.done(rootConv, unit, "all done")
		h.exitPod(fx.root.Name)
		prev = next
	}

	h.assertChainEndedAtRoot(fx.root.Name, []string{inner, leaf})
}

// assertChainEndedAtRoot checks the chain stopped at the root: no further
// member was created, every member run reached its parent, and no member result
// is left waiting anywhere. The root stays open.
func (h *chainHarness) assertChainEndedAtRoot(root string, members []string) {
	h.t.Helper()
	recs, err := stores.Conversations.List(context.Background(), state.ByAll, "")
	if err != nil {
		h.t.Fatalf("list conversations: %v", err)
	}
	if want := 1 + len(members); len(recs) != want {
		h.t.Fatalf("the chain must end at the root with %d conversations, found %d", want, len(recs))
	}
	if h.get(root).Phase == state.PhaseClosed {
		h.t.Fatal("the root must stay open")
	}
	for _, name := range members {
		runs, err := stores.Runs.List(context.Background(), state.Key(name))
		if err != nil || len(runs) == 0 {
			h.t.Fatalf("member %s recorded no run (err %v)", name, err)
		}
		for i := range runs {
			if !runs[i].RoutedToParent {
				h.t.Fatalf("member %s run %s never reached its parent", name, runs[i].RunID)
			}
		}
	}
}
