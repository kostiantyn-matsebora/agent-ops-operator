//go:build system

package system

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	natsstate "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/nats"
)

// conversation-inputs-on-convoy-queues section 6: the three properties only a
// real cluster decides about a conversation's input queue (the convoy queue
// "in.conversation", durable in the bus's own bucket).
//
//	6.1 an input waiting on the queue survives the bus AND the manager restarting
//	6.2 a replica of the earlier release appending to the record during the
//	    rollout loses nothing and runs nothing twice (design D11)
//	6.3 a run longer than the other queues' ack wait is not delivered again
//	    (design D6)
//
// All three read the same thing the console does: a conversation's waiting
// inputs on spec.inputs (the manager lists the queue there, the running one
// included) and the consumed ones on status.runs[].inputs. Each lane marks every
// input with a token of its own, so "once" is a count of that token across the
// run history, never an inference from the number of runs.

// inputHoldSlack is how long the held first run outlasts the restarts of 6.1,
// kept as one named number so the lane's margin is stated once.
const (
	// busRestartHoldSeconds keeps the first run inflight across a bus stop and
	// start plus a manager rollout (the rollout alone is bounded by 8m, a
	// typical one is two), so the pod's report always lands on the new manager
	// and the waiting inputs genuinely wait through both restarts.
	busRestartHoldSeconds = 540
	// otherQueuesLease is the bus-wide lease every queue without an ack wait of
	// its own runs under (lib/cqrs-command-nats defaultLeaseDuration, the lease
	// in.signal and the rest hold). The input family declares 65 minutes
	// instead, and 6.3 is the proof that the difference matters.
	otherQueuesLease = 5 * time.Minute
	// longRunSeconds outlasts otherQueuesLease with a margin, and stays far
	// inside the input family's own ack wait.
	longRunSeconds = int(otherQueuesLease/time.Second) + 45
	// inputSettleWindow is how long a lane keeps watching after the last input
	// ran: a duplicate delivery shows up as a further run inside it.
	inputSettleWindow = 45 * time.Second
)

// inputConversation opens a conversation whose first run holds for the given
// seconds, waits until that run is inflight and the console thread exists (so a
// console message is accepted at once), and removes it on cleanup.
func inputConversation(t *testing.T, e *Env, fp string, holdSeconds int) *agentopsv1alpha1.Conversation {
	t.Helper()
	ctx := context.Background()
	e.PostTask(t, SourceTasks, fp, fmt.Sprintf("hold %d", holdSeconds))
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() {
		_ = e.K.Delete(context.Background(), &agentopsv1alpha1.Conversation{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: conv.Name}})
	})
	waitFor(t, "the held run to be inflight", 3*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		if err != nil {
			return false, err
		}
		return c.Status.Inflight != nil, nil
	})
	t.Logf("%s: the held run of %s is inflight", time.Now().Format(time.TimeOnly), conv.Name)
	waitFor(t, "the console thread to carry a real id", 5*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		if err != nil {
			return false, err
		}
		return c.ThreadFor(SourceConsole) != nil, nil
	})
	t.Logf("%s: the console thread of %s exists", time.Now().Format(time.TimeOnly), conv.Name)
	return conv
}

// inputMarkers are n distinct tokens for one lane. Fixed width, so no token is
// a prefix of another and strings.Contains counts exactly.
func inputMarkers(stamp, lane string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("in-%s-%s-%02d", lane, stamp, i)
	}
	return out
}

// sendMarkedInputs sends one console message per marker, in order. A 2xx is the
// manager accepting the input, which is when it is queued.
func sendMarkedInputs(t *testing.T, e *Env, conv string, markers []string) {
	t.Helper()
	for _, m := range markers {
		if code, out := e.ConsoleSend(t, conv, "echo "+m); code/100 != 2 {
			t.Fatalf("send %s: %d %s", m, code, out)
		}
	}
}

// timesRan counts the recorded inputs mentioning marker across the run history.
func timesRan(c *agentopsv1alpha1.Conversation, marker string) int {
	n := 0
	for i := range c.Status.Runs {
		for _, in := range c.Status.Runs[i].Inputs {
			if strings.Contains(in.Text, marker) {
				n++
			}
		}
	}
	return n
}

// isWaiting reports whether marker is on the conversation's waiting list (the
// queue, plus the record's own deprecated list while a migration is pending).
func isWaiting(c *agentopsv1alpha1.Conversation, marker string) bool {
	for _, in := range c.Spec.Inputs { //nolint:staticcheck // the read surface lists the waiting inputs in spec.inputs
		if strings.Contains(in.Payload, marker) {
			return true
		}
	}
	return false
}

// assertNoInputLost fails unless every marker is waiting or has run. A marker
// that is neither was dropped by the restart.
func assertNoInputLost(t *testing.T, e *Env, conv string, markers []string, when string) {
	t.Helper()
	waitFor(t, "the conversation to read back "+when, 5*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(context.Background(), conv)
		if err != nil {
			return false, nil // the store answers again a moment after the restart
		}
		for _, m := range markers {
			if !isWaiting(c, m) && timesRan(c, m) == 0 {
				return false, fmt.Errorf("input %s is neither waiting nor run %s", m, when)
			}
		}
		return true, nil
	})
}

// inputWant is what a lane expects of a conversation's history once its inputs
// are through: each marker once, in this many runs, within the timeout.
type inputWant struct {
	markers []string
	runs    int
	timeout time.Duration
}

// awaitEveryInputRanOnce waits until every marker has run, keeps watching for
// inputSettleWindow, and then requires each to have run exactly once, no
// input left waiting and no run in the history that none of the markers (nor
// the opening input) accounts for.
func awaitEveryInputRanOnce(t *testing.T, e *Env, conv string, w inputWant) *agentopsv1alpha1.Conversation {
	t.Helper()
	ctx := context.Background()
	markers, wantRuns, timeout := w.markers, w.runs, w.timeout
	waitFor(t, "every input to have run", timeout, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv)
		if err != nil {
			return false, nil
		}
		for _, m := range markers {
			if timesRan(c, m) == 0 {
				return false, nil
			}
		}
		return c.Status.Inflight == nil, nil
	})
	time.Sleep(inputSettleWindow)
	c, err := e.K.Conversation(ctx, conv)
	if err != nil {
		t.Fatalf("reading %s after the settle window: %v", conv, err)
	}
	for _, m := range markers {
		if got := timesRan(c, m); got != 1 {
			t.Errorf("input %s ran %d times, want exactly once", m, got)
		}
	}
	if len(c.Spec.Inputs) != 0 { //nolint:staticcheck // the read surface lists the waiting inputs in spec.inputs
		t.Errorf("inputs still waiting after every one ran: %+v", c.Spec.Inputs) //nolint:staticcheck // as above
	}
	if got := len(c.Status.Runs); got != wantRuns {
		t.Errorf("%d runs recorded, want %d (one per input)", got, wantRuns)
	}
	if t.Failed() {
		t.FailNow()
	}
	return c
}

// 6.1 — inputs waiting on the queue are delivered once across a bus restart AND
// a manager restart.
//
// The first run holds, so the conversation is Working and everything sent after
// it WAITS on the queue (the record holds none of them). The bus's servers are
// then withdrawn and restored, and the manager rolled. Nothing may be dropped
// (the queue is NeverDrop and kept in the bus's own bucket, design D1), and
// once the held run reports, each waiting input runs once: a redelivery after
// the restart would show as a second run of the same token.
func TestConversationInputsWaitingSurviveBusAndManagerRestart(t *testing.T) {
	requireNats(t)
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)

	conv := inputConversation(t, e, "e2e-inputs-restart-"+stamp, busRestartHoldSeconds)
	markers := inputMarkers(stamp, "restart", 4)
	sendMarkedInputs(t, e, conv.Name, markers)
	waitFor(t, "every input to be waiting behind the held run", time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		if err != nil {
			return false, err
		}
		for _, m := range markers {
			if !isWaiting(c, m) {
				return false, nil
			}
		}
		return true, nil
	})

	// Registered before the risky call: the bundle comes back even if an
	// assertion below fails.
	t.Cleanup(func() { scaleNatsStatefulSet(t, context.Background(), e, 3) })
	t.Logf("%s: %d inputs waiting, stopping the bus", time.Now().Format(time.TimeOnly), len(markers))
	scaleNatsStatefulSet(t, ctx, e, 0)
	scaleNatsStatefulSet(t, ctx, e, 3)
	t.Logf("%s: the bus is back, rolling the manager", time.Now().Format(time.TimeOnly))
	assertNoInputLost(t, e, conv.Name, markers, "after the bus restarted")

	if err := restartManagerSchedulable(ctx, e.Cluster); err != nil {
		t.Fatalf("restart the manager: %v", err)
	}
	assertNoInputLost(t, e, conv.Name, markers, "after the manager restarted")
	t.Logf("%s: the manager is back, no input lost", time.Now().Format(time.TimeOnly))

	// The held run plus one per input.
	awaitEveryInputRanOnce(t, e, conv.Name, inputWant{markers, 1 + len(markers), 25 * time.Minute})
}

// 6.2 — the rollout of design D11: a replica of the earlier release still
// appends inputs to the conversation RECORD while the new release reads the
// queue. The sweep (a timer, not a one-off) moves each onto the queue under its
// own id, so every input runs once and none is run twice, even one an old
// replica writes back after the sweep has moved it.
//
// THE EARLIER RELEASE IS SIMULATED, NOT RUN. This pack installs one chart at
// one image tag and holds no image of the release before the input queue, so
// the old replica's one observable act is reproduced exactly: an append to the
// record's own input list, made directly in the store and not through the
// manager (legacyRecordWriter). It is made WHILE the manager is rolling, and
// once more after it, which is what the old replica's late write looks like.
func TestConversationInputsAppendedByEarlierReleaseDuringRolloutRunOnce(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)
	fp := "e2e-inputs-rollout-" + stamp

	e.PostTask(t, SourceTasks, fp, "echo "+fp)
	conv := e.ConversationFor(t, fp, 2*time.Minute)
	t.Cleanup(func() {
		_ = e.K.Delete(context.Background(), &agentopsv1alpha1.Conversation{ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: conv.Name}})
	})
	e.WaitRun(t, conv.Name, 1, 4*time.Minute)

	writer := newLegacyRecordWriter(t, e)
	var (
		mu       sync.Mutex
		appended []string
	)
	appendOne := func() error {
		mu.Lock()
		id := fmt.Sprintf("in-legacy-%s-%02d", stamp, len(appended))
		mu.Unlock()
		if err := writer.Append(ctx, conv.Name, id, "echo "+id); err != nil {
			return err
		}
		mu.Lock()
		appended = append(appended, id)
		mu.Unlock()
		return nil
	}

	// The old replica keeps appending for as long as the rollout lasts.
	const maxLegacyDuringRollout = 8
	stop := make(chan struct{})
	writerDone := make(chan error, 1)
	go func() {
		for i := 0; i < maxLegacyDuringRollout; i++ {
			if err := appendOne(); err != nil {
				writerDone <- err
				return
			}
			select {
			case <-stop:
				writerDone <- nil
				return
			case <-time.After(8 * time.Second):
			}
		}
		writerDone <- nil
	}()
	rollErr := restartManagerSchedulable(ctx, e.Cluster)
	close(stop)
	if err := <-writerDone; err != nil {
		t.Fatalf("the earlier release's append: %v", err)
	}
	if rollErr != nil {
		t.Fatalf("roll the manager: %v", rollErr)
	}
	// The late write of a replica not yet replaced.
	for i := 0; i < 2; i++ {
		if err := appendOne(); err != nil {
			t.Fatalf("the earlier release's late append: %v", err)
		}
	}

	// The sweep moves the first and it runs; the old replica then writes the
	// same input back, having read the record before the sweep cleared it.
	first := fmt.Sprintf("in-legacy-%s-%02d", stamp, 0)
	waitFor(t, "the first legacy input to run", 5*time.Minute, func() (bool, error) {
		c, err := e.K.Conversation(ctx, conv.Name)
		if err != nil {
			return false, nil
		}
		return timesRan(c, first) > 0, nil
	})
	if err := writer.Append(ctx, conv.Name, first, "echo "+first); err != nil {
		t.Fatalf("the earlier release's stale rewrite: %v", err)
	}

	mu.Lock()
	markers := append([]string(nil), appended...)
	mu.Unlock()
	awaitEveryInputRanOnce(t, e, conv.Name, inputWant{markers, 1 + len(markers), 25 * time.Minute})
}

// 6.3 — a run longer than the ack wait of the other queues is not delivered a
// second time (design D6).
//
// Every queue without an ack wait of its own hands a message on after five
// minutes unanswered. A run is held past that, with a second input waiting
// behind it. The input family declares 65 minutes, so the first input stays
// leased through the whole run, and when it reports it settles: it is run once,
// not again after the pod's next poll, and the input behind it runs once too.
// Had the lease been the shared five minutes, the long run's settle would have
// found its lease lapsed and the same input would have been claimed anew.
func TestConversationInputRunLongerThanOtherQueuesAckWaitIsNotDeliveredAgain(t *testing.T) {
	fullTier(t)
	e := requireEnv(t)
	ctx := context.Background()
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)

	fp := "e2e-inputs-longrun-" + stamp
	conv := inputConversation(t, e, fp, longRunSeconds)
	started := time.Now()
	markers := inputMarkers(stamp, "long", 1)
	sendMarkedInputs(t, e, conv.Name, markers)

	// Past the other queues' lease, with the run still going.
	time.Sleep(time.Until(started.Add(otherQueuesLease + 20*time.Second)))
	c, err := e.K.Conversation(ctx, conv.Name)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status.Inflight == nil || len(c.Status.Runs) != 0 {
		t.Fatalf("the long run must still be inflight past %s: inflight=%v runs=%d", otherQueuesLease, c.Status.Inflight, len(c.Status.Runs))
	}
	// The held input is a task whose text lives in a blob, so it lists with no
	// payload of its own: it is the queue's entry that is not the marker.
	if len(c.Spec.Inputs) != 2 || !isWaiting(c, markers[0]) { //nolint:staticcheck // the read surface lists the waiting inputs in spec.inputs
		t.Fatalf("the held input and the one behind it must both still be on the queue: %+v", c.Spec.Inputs) //nolint:staticcheck // as above
	}

	// The held input's own text is the directive, recorded on its run once.
	done := awaitEveryInputRanOnce(t, e, conv.Name, inputWant{markers, 2, 10 * time.Minute})
	if got := timesRan(done, fmt.Sprintf("hold %d", longRunSeconds)); got != 1 {
		t.Fatalf("the long run's input was recorded %d times, want once", got)
	}
}

// ---- the earlier release's writer ------------------------------------------

// legacyRecordWriter does what a replica of the release before the input queue
// did to a conversation: append an input to the record's own list.
type legacyRecordWriter interface {
	Append(ctx context.Context, conversation, inputID, payload string) error
}

// newLegacyRecordWriter picks the writer that matches where this run's
// conversation records live.
func newLegacyRecordWriter(t *testing.T, e *Env) legacyRecordWriter {
	t.Helper()
	if e.K.StateURL == "" {
		return kubeRecordWriter{k: e.K}
	}
	return openNatsRecordWriter(t, e)
}

// kubeRecordWriter appends to spec.inputs of the Conversation object (the kube
// backend's record).
type kubeRecordWriter struct{ k *Kube }

func (w kubeRecordWriter) Append(ctx context.Context, conversation, inputID, payload string) error {
	for attempt := 0; attempt < 10; attempt++ {
		var c agentopsv1alpha1.Conversation
		if err := w.k.Get(ctx, types.NamespacedName{Namespace: ConversationsNamespace, Name: conversation}, &c); err != nil {
			return err
		}
		c.Spec.Inputs = append(c.Spec.Inputs, agentopsv1alpha1.InputItem{ //nolint:staticcheck // this IS the earlier release's write
			ID: inputID, Type: agentopsv1alpha1.InputTask, Payload: payload, ReceivedAt: metav1.Now(),
		})
		err := w.k.Update(ctx, &c)
		if err == nil {
			return nil
		}
		if !apierrors.IsConflict(err) {
			return err
		}
	}
	return fmt.Errorf("append to %s: still conflicting after 10 attempts", conversation)
}

// stateRecordWriter appends to a conversation's stored record through the same
// Collection contract the earlier release wrote with, opened on the state
// server over a port-forward. Only the backend's own package speaks the
// transport, so this reaches it through that package's public door and starts
// none of the sweeps the manager runs (Backend.Run is never called).
//
// ONE CONNECTION PER APPEND. A collection reads through a mirror its own watch
// keeps current, and over a host port-forward the watch's ordered consumers stop
// being delivered to within seconds of the first write ("consumer not active"),
// so a second read on the same connection waits out its deadline. A fresh
// connection's first read and write always succeed, and an old replica's append
// is one read-modify-write anyway.
type stateRecordWriter struct {
	url   string
	creds natsCredential
	scope string
	repl  int
}

func openNatsRecordWriter(t *testing.T, e *Env) *stateRecordWriter {
	t.Helper()
	ctx := context.Background()
	fwd, err := e.Cluster.Forward(Namespace, "svc/agentops-nats-client", natsClientPort)
	if err != nil {
		t.Fatalf("forward the state server: %v", err)
	}
	t.Cleanup(fwd.Stop)
	return &stateRecordWriter{
		url:   fmt.Sprintf("nats://127.0.0.1:%d", fwd.Port),
		creds: readStateServerCredential(ctx, t, e),
		scope: Namespace,
		repl:  managerNatsReplicas(ctx, t, e),
	}
}

// open connects and opens the stores, returning the conversations collection and
// the function that releases both.
func (w *stateRecordWriter) open(ctx context.Context) (state.Collection[state.ConversationRecord], func(), error) {
	conn, err := natsstate.Connect(natsstate.Config{
		URL: w.url, User: w.creds.user, Password: w.creds.password,
		Replicas: w.repl, ConnectTimeout: 15 * time.Second,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("connect to the state server: %w", err)
	}
	openCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	backend, err := natsstate.OpenStores(openCtx, conn, w.scope)
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("open the state stores: %w", err)
	}
	return backend.Stores.Conversations, func() { backend.Close(); conn.Close() }, nil
}

// natsClientPort is the state server's client port.
const natsClientPort = 4222

type natsCredential struct{ user, password string }

func readStateServerCredential(ctx context.Context, t *testing.T, e *Env) natsCredential {
	t.Helper()
	var secret corev1.Secret
	if err := e.K.Get(ctx, types.NamespacedName{Namespace: Namespace, Name: busCredentialSecret}, &secret); err != nil {
		t.Fatalf("read the state server's credential: %v", err)
	}
	return natsCredential{user: string(secret.Data["user"]), password: string(secret.Data["password"])}
}

// managerNatsReplicas reads the replica count the manager opens its buckets
// with, so opening them here changes nothing about them.
func managerNatsReplicas(ctx context.Context, t *testing.T, e *Env) int {
	t.Helper()
	var dep appsv1.Deployment
	if err := e.K.Get(ctx, types.NamespacedName{Namespace: Namespace, Name: "agentops-manager"}, &dep); err != nil {
		t.Fatal(err)
	}
	containers := dep.Spec.Template.Spec.Containers
	for i := range containers {
		for _, ev := range containers[i].Env {
			if ev.Name != "NATS_REPLICAS" {
				continue
			}
			n, err := strconv.Atoi(ev.Value)
			if err != nil {
				t.Fatalf("NATS_REPLICAS %q: %v", ev.Value, err)
			}
			return n
		}
	}
	t.Fatal("the manager carries no NATS_REPLICAS")
	return 0
}

func (w *stateRecordWriter) Append(ctx context.Context, conversation, inputID, payload string) error {
	conversations, release, err := w.open(ctx)
	if err != nil {
		return err
	}
	defer release()
	_, err = state.Mutate(ctx, conversations, state.Key(conversation), func(rec *state.ConversationRecord) error {
		rec.Inputs = append(rec.Inputs, state.InputItem{ //nolint:staticcheck // this IS the earlier release's write
			ID: inputID, Type: string(agentopsv1alpha1.InputTask), Payload: payload, ReceivedAt: time.Now().UTC(),
		})
		return nil
	})
	if err != nil {
		return fmt.Errorf("append input %s to conversation %s: %w", inputID, conversation, err)
	}
	return nil
}
