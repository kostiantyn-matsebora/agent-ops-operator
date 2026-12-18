//go:build system

package system

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// conversation-inputs-on-convoy-queues, task 6 (6.1-6.3): the three system
// lanes design D1/D6/D11 ask for, against a real cluster, a real deployed
// manager and a real NATS-backed command bus. Every lane here is FULL TIER
// ONLY — each restarts or rolls something shared, the same reasoning every
// other restart/roll lane in this package (async_system_test.go,
// correlation_test.go) already gates on.

// runCountAssertion is assertExactlyNFinishedRuns' own expectation: exactly
// n finished runs, read after buffer, reported under what on failure.
type runCountAssertion struct {
	n      int
	buffer time.Duration
	what   string
}

// assertExactlyNFinishedRuns waits spec.buffer past whatever already settled
// n finished runs, then re-reads the conversation and fails unless the
// finished count is still EXACTLY spec.n — never fewer (lost), never more
// (redelivered and run twice).
func assertExactlyNFinishedRuns(ctx context.Context, t *testing.T, e *Env, name string, spec runCountAssertion) {
	t.Helper()
	time.Sleep(spec.buffer)
	c, err := e.K.Conversation(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	finished := 0
	for i := range c.Status.Runs {
		if c.Status.Runs[i].FinishedAt != nil {
			finished++
		}
	}
	if finished != spec.n {
		t.Fatalf("%s: want exactly %d finished run(s) after the buffer, got %d: %+v", spec.what, spec.n, finished, c.Status.Runs)
	}
}

// replySignalBody is postReplySignal's own wire body, built directly here
// rather than through that helper because 6.1's manager-restart half needs
// to feed it to postDuringRestart (async_e2e_test.go), whose signature
// takes a raw body rather than posting itself.
func replySignalBody(conv *agentopsv1alpha1.Conversation, channel, text, sender string) []byte {
	b, _ := json.Marshal(map[string]any{"source": SourceConsole, "signals": []any{map[string]any{
		"initiationId":   conv.Spec.CorrelationID,
		"conversationId": string(conv.UID),
		"kind":           "chat",
		"payload":        text,
		"labels":         map[string]string{"agentops.dev/channel": channel, "agentops.dev/sender": sender},
	}}})
	return b
}

// ---- 6.1 ----------------------------------------------------------------

// TestInConversationInputSurvivesManagerAndBusRestartRunsExactlyOnce is task
// 6.1: an input still WAITING on the "in.conversation" queue — never a
// claimed or settled one — must survive a manager restart and, separately,
// a rolling bus-server restart, and run EXACTLY once on the other side.
//
// Mirrors async_system_test.go's own
// TestAsyncManagerRestartAndBusServerRestartLoseNoAcceptedTask (section
// 11.5) one level down: that test proves the general command-bus surface
// loses no ACCEPTED TASK across either restart; this one proves the SAME
// fact specifically for the conversation input family (design
// conversation-inputs-on-convoy-queues D1/D6), observed as the conversation
// actually RUNNING the input exactly once, not merely the bus settling a
// task — "in.conversation" has no accept-side task id of its own to watch
// (appendInput submits it from inside the "in.signal" consumer, after the
// 202 this test's own caller already saw), so the conversation's own run
// count is the one surface both halves watch.
func TestInConversationInputSurvivesManagerAndBusRestartRunsExactlyOnce(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()

	t.Run("manager restart", func(t *testing.T) {
		assertInConversationInputSurvivesManagerRestart(ctx, t, e)
	})
	t.Run("bus-server rolling restart", func(t *testing.T) {
		assertInConversationInputSurvivesBusServerRollingRestart(ctx, t, e)
	})
}

func assertInConversationInputSurvivesManagerRestart(ctx context.Context, t *testing.T, e *Env) {
	t.Helper()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)
	fp := "e2e-inconv-restart-mgr-" + stamp

	e.PostTask(t, SourceTasks, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute) //nolint:contextcheck // ConversationFor takes no context parameter, pre-existing across the package
	t.Cleanup(func() { _ = e.K.Delete(ctx, conv) })
	conv = e.WaitRun(t, conv.Name, 1, 3*time.Minute) //nolint:contextcheck // WaitRun takes no context parameter, pre-existing across the package

	// Raced exactly like 11.5's own close: the POST is retried across the
	// manager's own genuine unavailability, proving the reply is accepted
	// (and so durably queued) WHILE the restart is in flight, not safely
	// sequenced around it.
	body := replySignalBody(conv, ChannelConsole, "continue "+fp, "system-pack-6.1")
	var replyCode int
	var replyAccepted acceptedWire
	var replyErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		replyCode, replyAccepted, replyErr = postDuringRestart(ctx, e.Manager.URL()+"/signal/inbound", bearerPrefix+e.Values.AdapterToken, body, 6*time.Minute)
	}()
	if err := restartManagerSchedulable(ctx, e.Cluster); err != nil {
		t.Fatalf("restarting the manager: %v", err)
	}
	wg.Wait()
	if replyErr != nil || replyCode != 202 || len(replyAccepted.TaskIDs) != 1 {
		t.Fatalf("accepting the reply across the restart: code=%d err=%v accepted=%+v", replyCode, replyErr, replyAccepted)
	}

	conv = e.WaitRun(t, conv.Name, 2, 7*time.Minute) //nolint:contextcheck // WaitRun takes no context parameter, pre-existing across the package
	assertExactlyNFinishedRuns(ctx, t, e, conv.Name, runCountAssertion{n: 2, buffer: 30 * time.Second,
		what: "a reply still queued on in.conversation across a manager restart"})
}

func assertInConversationInputSurvivesBusServerRollingRestart(ctx context.Context, t *testing.T, e *Env) {
	t.Helper()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)
	fp := "e2e-inconv-restart-bus-" + stamp

	e.PostTask(t, SourceTasks, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute) //nolint:contextcheck // ConversationFor takes no context parameter, pre-existing across the package
	t.Cleanup(func() { _ = e.K.Delete(ctx, conv) })
	conv = e.WaitRun(t, conv.Name, 1, 3*time.Minute) //nolint:contextcheck // WaitRun takes no context parameter, pre-existing across the package

	// Captured once, up front, for the same reason 11.5's own bus-roll half
	// gives: rolling each ordinal exactly once is a true rolling restart,
	// never a re-list that could pick the same, already-recreated ordinal
	// again.
	pods := natsPods(t, ctx, e)
	names := make([]string, 0, len(pods))
	for i := range pods {
		names = append(names, pods[i].Name)
	}
	if len(names) < 3 {
		t.Fatalf("need the bundle's own 3 replicas to roll one at a time, got %d", len(names))
	}

	for i, name := range names {
		text := fmt.Sprintf("continue bus-roll-%d-%s", i, stamp)
		code, accepted := postReplySignal(t, e, SourceConsole, conv, ChannelConsole, text, "system-pack-6.1")
		if code != 202 || len(accepted.TaskIDs) != 1 {
			t.Fatalf("accepting reply %d: %d %+v", i, code, accepted)
		}
		if err := e.K.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: name}},
			client.GracePeriodSeconds(0)); err != nil {
			t.Fatal(err)
		}
		waitNatsStatefulSetReady(t, ctx, e, int32(len(names)))
	}

	conv = e.WaitRun(t, conv.Name, 1+len(names), 8*time.Minute) //nolint:contextcheck // WaitRun takes no context parameter, pre-existing across the package
	assertExactlyNFinishedRuns(ctx, t, e, conv.Name, runCountAssertion{n: 1 + len(names), buffer: 30 * time.Second,
		what: "every reply queued behind the next across a rolling bus-server restart"})
}

// ---- 6.2 ----------------------------------------------------------------

// TestLegacyInputSweptMidManagerRollRunsExactlyOnce is task 6.2: during N's
// rollout an OLD replica may still append directly to a conversation's
// legacy Spec.Inputs field (design conversation-inputs-on-convoy-queues
// D11) — no literal pre-migration binary exists to produce that write for
// real, so this stands in for it the same way
// state_nats_upgrade_test.go's own lanes directly manipulate cluster state
// to stand in for a release boundary (pinToKubeBackend's PATTERN, not its
// mechanics): a direct kube-client patch of Spec.Inputs, racing a real
// manager roll, exactly as correlation_test.go's own backdateSourceCooldown
// patches a live CR's status directly.
//
// Gated to the kube state-store backend (requireKube): Spec.Inputs lives on
// the Conversation CUSTOM RESOURCE, which exists as a Kubernetes object at
// all only under that backend (structure.md: "Conversation... CRs under the
// kube backend") — under nats, there is no Kubernetes object for an old
// replica to have appended to in the first place, so the scenario this lane
// proves does not arise there.
func TestLegacyInputSweptMidManagerRollRunsExactlyOnce(t *testing.T) {
	fullTier(t)
	requireKube(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)
	fp := "e2e-legacy-sweep-" + stamp

	e.PostTask(t, SourceTasks, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() { _ = e.K.Delete(ctx, conv) })
	conv = e.WaitRun(t, conv.Name, 1, 3*time.Minute)

	legacyID := "legacy-" + stamp
	legacyPayload := "echo " + legacyID

	var wg sync.WaitGroup
	var rollErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		rollErr = restartManagerSchedulable(ctx, e.Cluster)
	}()

	// The direct kube-API write never depends on the manager being up — an
	// old replica's own append went straight to the apiserver too — so this
	// races the roll exactly as the task asks, rather than being safely
	// sequenced around it.
	var cr agentopsv1alpha1.Conversation
	if err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: conv.Name}, &cr); err != nil {
		t.Fatalf("reading the live Conversation CR to simulate an old replica's append: %v", err)
	}
	patch := client.MergeFrom(cr.DeepCopy())
	cr.Spec.Inputs = append(cr.Spec.Inputs, agentopsv1alpha1.InputItem{ //nolint:staticcheck // standing in for an old replica's own write to the deprecated field (design D11)
		ID: legacyID, Type: agentopsv1alpha1.InputTask, Payload: legacyPayload,
	})
	if err := e.K.Patch(ctx, &cr, patch); err != nil {
		t.Fatalf("simulating an old replica's own append to Spec.Inputs mid-roll: %v", err)
	}

	wg.Wait()
	if rollErr != nil {
		t.Fatalf("rolling the manager: %v", rollErr)
	}

	// LegacyInputSweeper ticks every DefaultLegacyInputSweepInterval (1
	// minute, controller/legacyinputsweep.go) — the first tick once the
	// roll has settled finds the straggling write and submits it onto
	// "in.conversation", idempotent by its own id.
	conv = e.WaitRun(t, conv.Name, 2, 3*time.Minute)
	run := conv.Status.Runs[1]
	found := false
	for _, in := range run.Inputs {
		if strings.Contains(in.Text, legacyID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the second run must carry the swept legacy input: %+v", run)
	}
	assertExactlyNFinishedRuns(ctx, t, e, conv.Name, runCountAssertion{n: 2, buffer: 90 * time.Second,
		what: "a legacy record write patched directly mid-roll, swept exactly once"})

	if err := e.K.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: conv.Name}, &cr); err != nil {
		t.Fatal(err)
	}
	if len(cr.Spec.Inputs) != 0 { //nolint:staticcheck // asserting the sweeper cleared the legacy field it migrated
		t.Fatalf("the legacy field must be cleared once its input is swept onto the queue: %+v", cr.Spec.Inputs) //nolint:staticcheck // same assertion
	}
}

// ---- 6.3 / 10.3 / 10.7 -------------------------------------------------

// busLease is the bus-wide lease every claim without a delivery TTL shares,
// READ from commandbus/nats's own default (bus.go's defaultLeaseDuration) so
// this pack never carries a number of its own to drift from it. The default
// is unexported and the manager takes no env override, and a deployed
// manager reports it to a consumer only on the work endpoint (leaseMs), whose
// claim a probe would steal — so the source line is the one honest reader.
func busLease(t *testing.T) time.Duration {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(repoRoot(), "platform", "manager", "internal", "commandbus", "nats", "bus.go"))
	if err != nil {
		t.Fatalf("reading the bus's own lease default: %v", err)
	}
	m := regexp.MustCompile(`defaultLeaseDuration\s*=\s*(\d+)\s*\*\s*time\.(Second|Minute)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("commandbus/nats/bus.go no longer declares defaultLeaseDuration as N * time.Second|Minute: teach busLease the new shape")
	}
	n, _ := strconv.Atoi(string(m[1]))
	if string(m[2]) == "Minute" {
		return time.Duration(n) * time.Minute
	}
	return time.Duration(n) * time.Second
}

// TestInConversationRunLongerThanTheBusLeaseIsHeldByRenewalAndRunsOnce is
// tasks 10.3 and 10.7 (one lane: both ask for a run longer than the lease
// held by renewal and delivered once). The family keeps no lease of its own
// (design D6): the input-consumer renews the claim against the bus-wide lease
// for as long as the run lasts. The stub's `hold` directive keeps a run
// inflight for a chosen time with nothing but the consumer's renewals
// standing between the claim and its lapse, so a hold one margin past the
// lease is as short as this lane can be and still prove the point.
//
// The contract asserted: the claim's task uid never changes mid-run (a lapse
// would redeliver the message), the consumer container never restarts, and
// exactly one run finishes.
func TestInConversationRunLongerThanTheBusLeaseIsHeldByRenewalAndRunsOnce(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)
	fp := "e2e-inconv-renewal-" + stamp

	hold := busLease(t) + 40*time.Second // one renewal cycle's margin past the lease
	e.PostTask(t, SourceTasks, fp, fmt.Sprintf("hold %d", int(hold.Seconds())))
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() { _ = e.K.Delete(ctx, conv) })

	waitFor(t, "the held run to be inflight", 2*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		if err != nil {
			return false, err
		}
		conv = c
		return c.Status.Inflight != nil, nil
	})
	taskUID, runID, pod := conv.Status.Inflight.TaskUID, conv.Status.Inflight.RunID, conv.Status.RuntimePod
	if taskUID == "" || runID == "" {
		t.Fatalf("an inflight run must carry the task uid it claimed and its run id: %+v", conv.Status.Inflight)
	}

	stableUntil := time.Now().Add(hold - 30*time.Second)
	for time.Now().Before(stableUntil) {
		c, err := e.K.Conversation(ctx, conv.Name)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Status.Runs) > 0 {
			t.Fatalf("the held run finished before its own hold elapsed: %+v", c.Status.Runs)
		}
		if c.Status.Inflight == nil || c.Status.Inflight.TaskUID != taskUID || c.Status.Inflight.RunID != runID {
			t.Fatalf("the claim changed mid-run (task %q run %q -> %+v): the lease lapsed and the input was redelivered while renewal should have held it", taskUID, runID, c.Status.Inflight)
		}
		time.Sleep(20 * time.Second)
	}

	conv = e.WaitRun(t, conv.Name, 1, 3*time.Minute)
	run := conv.Status.Runs[0]
	if run.Status != "succeeded" || !strings.Contains(run.Result, "held for") {
		t.Fatalf("the held run must complete successfully, reporting how long it held: %+v", run)
	}
	if conv.Status.Inflight != nil {
		t.Fatalf("the claim must be cleanly settled once the held run reports, got %+v", conv.Status.Inflight)
	}
	if n := containerRestarts(ctx, t, e, pod, "input-consumer"); n != 0 {
		t.Fatalf("renewal must hold the claim without the input-consumer restarting, it restarted %d time(s)", n)
	}
	assertExactlyNFinishedRuns(ctx, t, e, conv.Name, runCountAssertion{n: 1, buffer: 30 * time.Second,
		what: "a run longer than the bus-wide lease, held by renewal"})
}
