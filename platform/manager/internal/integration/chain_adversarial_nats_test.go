package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// These are the adversarial variants of the nested chain test (task 5.3): the
// ways a parent's input can sit on the bus with no pod to run it. Each plays
// the production shape, the nats state store with the nats bus, and each asks
// whether the reconciler, woken only by the record feed and by pod events,
// ever provisions the pod.

// mkLoneConversation creates one plain conversation with no input and no pod.
func mkLoneConversation(t *testing.T, h *chainHarness, name string) *state.ConversationRecord {
	t.Helper()
	mkProfile(t, "prof-lone")
	mkRuntime(t, "lone-rt", "example/agent:lone", "")
	if _, _, err := stores.Conversations.Create(context.Background(), state.Key(name), state.ConversationRecord{
		Name: name, ProfileRef: "prof-lone", RuntimeRef: "lone-rt",
	}); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	return h.get(name)
}

// memberResult delivers a member's result to conv the way /work/done does.
func (h *chainHarness) memberResult(conv *state.ConversationRecord, id, result string) {
	h.t.Helper()
	err := h.srv.Router.AppendMemberResult(context.Background(), &state.Provenance{Parent: conv.ID, Entry: "worker"}, "member-"+id, "member-"+id, id, result)
	if err != nil {
		h.t.Fatalf("deliver member result %s: %v", id, err)
	}
}

// awaitResultClaim waits for a new pod of conv and claims its input, which must
// carry want.
func (h *chainHarness) awaitResultClaim(conv string, not types.UID, want string) {
	h.t.Helper()
	pod := h.awaitNewPod(conv, not)
	unit := h.claim(h.get(conv), pod)
	if !strings.Contains(unit.PromptText, want) {
		h.t.Fatalf("the new pod of %s must be handed %q, got %q", conv, want, unit.PromptText)
	}
}

// A pull left behind by a pod that exited (its caller is gone) must not keep
// the member result that arrives next.
func TestChainAnAbandonedPullDoesNotHoldAMemberResult(t *testing.T) {
	h := startChain(t, stateNats)
	parent := mkLoneConversation(t, h, "lone-abandoned")

	ctx, leave := context.WithCancel(context.Background())
	pulled := make(chan struct{})
	go func() {
		defer close(pulled)
		_ = adapterReqCtx(ctx, h.srv, adapterHTTPReq{
			Method: "GET", Token: h.srv.AdapterToken,
			Path: "/work?convo=" + parent.ID + "&pod=agentops-conv-lone-abandoned&consumer=agentops-conv-lone-abandoned&wait=30",
		})
	}()
	time.Sleep(500 * time.Millisecond) // the pull is parked on the key's claim
	leave()
	<-pulled

	h.memberResult(parent, "r1", "the member's result")
	h.awaitResultClaim(parent.Name, "", "the member's result")
}

// A claim held by a consumer that is gone, with no run on the record to say so
// (the manager died between the claim and the record write), is the old
// stranded-input shape. The lease is the only thing that returns it, so the
// reconciler has to come back for it.
func TestChainAClaimFromAVanishedConsumerIsPickedUpWhenItsLeaseLapses(t *testing.T) {
	h := startChain(t, stateNats)
	parent := mkLoneConversation(t, h, "lone-ghost")
	var claimer commandbus.KeyClaimer = h.bus

	got := make(chan error, 1)
	go func() {
		_, err := claimer.ClaimKey(context.Background(), convinput.Queue, commandbus.Key(parent.Name), "ghost")
		got <- err
	}()
	time.Sleep(500 * time.Millisecond) // the ghost is parked on the key's claim
	h.memberResult(parent, "r1", "the ghost holds this")
	if err := <-got; err != nil {
		t.Fatalf("the ghost's claim: %v", err)
	}
	// The ghost never renews, settles or reports: the lease lapses on its own.
	h.awaitResultClaim(parent.Name, "", "the ghost holds this")
}

// A pod that dies mid-run, holding its claim: the reconciler returns the claim
// at once and the next pod runs the same input again.
func TestChainAPodThatDiesMidRunHandsItsInputToTheNextPod(t *testing.T) {
	h := startChain(t, stateNats)
	parent := mkLoneConversation(t, h, "lone-died")
	submitItem(t, h.srv, parent.Name, agentopsv1alpha1.InputItem{ID: "died-1", Type: agentopsv1alpha1.InputTask, Payload: "the work that survives its pod"})

	pod := h.awaitNewPod(parent.Name, "")
	h.claim(h.get(parent.Name), pod)
	h.exitPod(parent.Name) // no report: the pod is simply gone

	h.awaitResultClaim(parent.Name, pod.UID, "the work that survives its pod")
}

// A run that failed with a delay, whose pod then ended: the input waits out
// its backoff, and the reconciler has to come back when it elapses.
func TestChainAFailedAttemptWhoseHarnessExitedIsRunAgainAfterItsBackoff(t *testing.T) {
	h := startChain(t, stateNats)
	parent := mkLoneConversation(t, h, "lone-backoff")
	submitItem(t, h.srv, parent.Name, agentopsv1alpha1.InputItem{ID: "backoff-1", Type: agentopsv1alpha1.InputTask, Payload: "retry me"})

	pod := h.awaitNewPod(parent.Name, "")
	unit := h.claim(h.get(parent.Name), pod)
	if rec := h.failed(h.get(parent.Name), pod, unit, "harness-exited"); rec.Code != 200 {
		t.Fatalf("POST /work/failed: %d %s", rec.Code, rec.Body.String())
	}
	h.exitPod(parent.Name)

	h.awaitResultClaim(parent.Name, pod.UID, "retry me")
}
