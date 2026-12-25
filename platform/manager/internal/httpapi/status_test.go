package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain/storagebreaker"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// handleStatus counts capacity the SAME way admission does -- from the live
// pod list, not from any status field -- so this pins that a pod without a
// matching Conversation, and a Conversation without a pod but nothing
// pending, are each counted exactly once, in the right bucket.
func TestHandleStatusCountsSlotsFromLivePodsNotStatus(t *testing.T) {
	runningPod := &corev1.Pod{}
	runningPod.Name, runningPod.Namespace = "conv-a-pod", "agent-ops"
	runningPod.Labels = map[string]string{kernel.LabelApp: kernel.LabelAppValue, kernel.LabelConversation: "conv-a"}
	runningPod.Status.Phase = corev1.PodRunning

	// conv-a has a pod: not waiting, whatever its own pending inputs say.
	convA := &agentopsv1alpha1.Conversation{}
	convA.Name, convA.Namespace = "conv-a", "agent-ops"
	convA.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r1"}

	// conv-b has no pod and inflight work: it IS waiting.
	convB := &agentopsv1alpha1.Conversation{}
	convB.Name, convB.Namespace = "conv-b", "agent-ops"
	convB.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r2"}

	// conv-c has no pod and nothing pending: idle, not waiting.
	convC := &agentopsv1alpha1.Conversation{}
	convC.Name, convC.Namespace = "conv-c", "agent-ops"

	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).WithObjects(runningPod, convA, convB, convC).Build()
	s := &Server{Reader: c, Conversations: testConversations(t, c, "agent-ops"), Client: c, Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, MaxActiveConversations: 5, Version: "test"}

	rec := httptest.NewRecorder()
	s.ensureCommands()
	httptransport.Query(s.Queries, decodeIgnoringParams[StatusQuery], httptransport.EncodeJSON[statusResponse])(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/status", http.NoBody))
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out statusResponse
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	if out.RuntimeSlots.InUse != 1 || out.RuntimeSlots.Waiting != 1 || out.RuntimeSlots.Max != 5 {
		t.Fatalf("slots: %+v", out.RuntimeSlots)
	}
	if out.Version != "test" {
		t.Fatalf("version not reported: %+v", out)
	}
	if out.Leader != "" {
		t.Fatalf("no lease exists: leader must be reported empty, not guessed: %q", out.Leader)
	}
}

// /status reports the members pool as an ADDITIVE sibling of RuntimeSlots
// (separate-member-slot-pool design D-6): a Coordinator member — CausedBy
// set — counts and waits against its own ceiling, never the conversations
// one, and the existing RuntimeSlots field keeps reporting conversations
// only.
func TestHandleStatusReportsTheMembersPoolSeparately(t *testing.T) {
	memberPod := &corev1.Pod{}
	memberPod.Name, memberPod.Namespace = "member-a-pod", "agent-ops"
	memberPod.Labels = map[string]string{kernel.LabelApp: kernel.LabelAppValue, kernel.LabelConversation: "member-a"}
	memberPod.Status.Phase = corev1.PodRunning

	memberA := &agentopsv1alpha1.Conversation{}
	memberA.Name, memberA.Namespace = "member-a", "agent-ops"
	memberA.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1"}
	memberA.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r1"}

	// member-b has no pod and inflight work: it is a WAITING member, never a
	// waiting conversation.
	memberB := &agentopsv1alpha1.Conversation{}
	memberB.Name, memberB.Namespace = "member-b", "agent-ops"
	memberB.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1"}
	memberB.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r2"}

	// an ordinary conversation, uncaused, also inflight with no pod.
	plain := &agentopsv1alpha1.Conversation{}
	plain.Name, plain.Namespace = "plain-a", "agent-ops"
	plain.Status.Inflight = &agentopsv1alpha1.InflightRun{RunID: "r3"}

	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).WithObjects(memberPod, memberA, memberB, plain).Build()
	s := &Server{
		Reader: c, Conversations: testConversations(t, c, "agent-ops"), Client: c,
		Namespaces:             kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"},
		MaxActiveConversations: 5, MaxActiveMembers: 2, Version: "test",
	}

	rec := httptest.NewRecorder()
	s.ensureCommands()
	httptransport.Query(s.Queries, decodeIgnoringParams[StatusQuery], httptransport.EncodeJSON[statusResponse])(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/status", http.NoBody))
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out statusResponse
	mustUnmarshal(t, rec.Body.Bytes(), &out)

	if out.MemberSlots.InUse != 1 || out.MemberSlots.Waiting != 1 || out.MemberSlots.Max != 2 {
		t.Fatalf("member slots: %+v", out.MemberSlots)
	}
	if out.RuntimeSlots.InUse != 0 || out.RuntimeSlots.Waiting != 1 || out.RuntimeSlots.Max != 5 {
		t.Fatalf("conversation slots must stay additive and exclude members: %+v", out.RuntimeSlots)
	}
}

// A Closed conversation is INERT (invariants.md: "no place in the FIFO
// waiting set") and can hold an input forever — one that arrived but was never
// run before close. Measured live: the console's
// Capacity widget and Queues page both counted these as waiting, inflating
// both by exactly the number of closed conversations holding leftover input.
func TestHandleStatusExcludesClosedConversationsFromWaiting(t *testing.T) {
	closed := &agentopsv1alpha1.Conversation{}
	closed.Name, closed.Namespace = "conv-closed", "agent-ops"
	closed.Status.Phase = agentopsv1alpha1.ConversationClosed

	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).WithObjects(closed).WithStatusSubresource(closed).Build()
	store := testConversations(t, c, "agent-ops")
	inputs := testInputQueue(store)
	if err := inputs.Submit(context.Background(), closed.Name, "in-1", state.InputItem{ID: "in-1", Type: state.InputTask}, nil); err != nil {
		t.Fatal(err)
	}
	s := &Server{Reader: c, Conversations: store, Inputs: inputs, Client: c, Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, MaxActiveConversations: 5, Version: "test"}

	rec := httptest.NewRecorder()
	s.ensureCommands()
	httptransport.Query(s.Queries, decodeIgnoringParams[StatusQuery], httptransport.EncodeJSON[statusResponse])(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/status", http.NoBody))
	var out statusResponse
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	if out.RuntimeSlots.Waiting != 0 {
		t.Fatalf("a closed conversation must never count as waiting, got %+v", out.RuntimeSlots)
	}
}

// An open breaker is reported as an install-wide storage outage on /status --
// the same fact MetricsSample turns into a gauge, from the one breaker both
// edges feed.
func TestHandleStatusReportsAnOpenStorageBreaker(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).Build()
	s := &Server{Reader: c, Conversations: testConversations(t, c, "agent-ops"), Client: c, Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}}
	for i := 0; i < storagebreaker.Threshold; i++ {
		s.breaker().Report()
	}

	rec := httptest.NewRecorder()
	s.ensureCommands()
	httptransport.Query(s.Queries, decodeIgnoringParams[StatusQuery], httptransport.EncodeJSON[statusResponse])(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/status", http.NoBody))
	var out statusResponse
	mustUnmarshal(t, rec.Body.Bytes(), &out)
	if out.StorageOutage == nil || out.StorageOutage.Since == "" || out.StorageOutage.ForSeconds < 0 {
		t.Fatalf("open breaker must be reported: %+v", out.StorageOutage)
	}

	sample := s.MetricsSample()
	if !sample.StorageOutage || sample.StorageOutageAge < 0 {
		t.Fatalf("MetricsSample must report the SAME outage: %+v", sample)
	}
}

// The lease holder is reported when readable, and empty -- never this
// replica's own name -- when the lease cannot be read at all.
func TestLeaderIdentityReadsTheLeaseHolder(t *testing.T) {
	holder := "agentops-manager-abc"
	lease := &coordinationv1.Lease{}
	lease.Name, lease.Namespace = LeaseName, "agent-ops"
	lease.Spec.HolderIdentity = &holder
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).WithObjects(lease).Build()
	s := &Server{Reader: c, Conversations: testConversations(t, c, "agent-ops"), Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}}

	if got := s.leaderIdentity(context.Background()); got != holder {
		t.Fatalf("got %q, want %q", got, holder)
	}

	empty := &Server{Reader: fake.NewClientBuilder().WithScheme(stateTestScheme(t)).Build(), Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}}
	if got := empty.leaderIdentity(context.Background()); got != "" {
		t.Fatalf("unreadable lease must report empty, got %q", got)
	}
}

// An unset ReplicaIdentity disables the check entirely — every existing
// test, and any Server wired with no leader election behind it, answers
// exactly as it always has.
func TestIsLeaderIsTrueWhenReplicaIdentityIsUnset(t *testing.T) {
	s := &Server{Reader: fake.NewClientBuilder().WithScheme(stateTestScheme(t)).Build(), Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}}
	if !s.isLeader(context.Background()) {
		t.Fatal("no ReplicaIdentity configured must always answer leader=true")
	}
}

// controller-runtime's own leaderelection.NewResourceLock mints the real
// Lease's HolderIdentity as os.Hostname()+"_"+a per-process uuid, never the
// bare ReplicaIdentity this process compares against. An exact-string
// match would have missed the bug that actually shipped: every leader-gated
// poll 503'd forever, even for the real leader (hardcode-manager-replicas).
// A prefix match recognizes it; it must not widen into matching a different
// replica whose name happens to be a prefix of this one's.
func TestIsLeaderMatchesTheUUIDSuffixedHolderIdentity(t *testing.T) {
	suffixed := "replica-b_f47ac10b-58cc-4372-a567-0e02b2c3d479"
	lease := &coordinationv1.Lease{}
	lease.Name, lease.Namespace = LeaseName, "agent-ops"
	lease.Spec.HolderIdentity = &suffixed
	c := fake.NewClientBuilder().WithScheme(stateTestScheme(t)).WithObjects(lease).Build()

	s := &Server{Reader: c, Conversations: testConversations(t, c, "agent-ops"), Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, ReplicaIdentity: "replica-b"}
	if !s.isLeader(context.Background()) {
		t.Fatal("a uuid-suffixed holder identity must still match the bare ReplicaIdentity it was derived from")
	}

	other := &Server{Reader: c, Conversations: testConversations(t, c, "agent-ops"), Namespaces: kernel.Namespaces{Control: "agent-ops", Conversations: "agent-ops"}, ReplicaIdentity: "replica-a"}
	if other.isLeader(context.Background()) {
		t.Fatal("a different replica's suffixed identity must not match — prefix, not substring")
	}
}

func mustUnmarshal(t *testing.T, body []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
}
