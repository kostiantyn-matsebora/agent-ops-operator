package chat

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	commandbusmemory "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/namespace"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// attemptFixture is a conversation bound to one channel, a Router over a bus
// whose clock the test moves, and the one input waiting to run.
type attemptFixture struct {
	r       *Router
	q       *OpQueue
	backing *commandbusmemory.Backing
	conv    state.ConversationRecord
}

func newAttemptFixture(t *testing.T) *attemptFixture {
	t.Helper()
	conv := boundConv("conv-1", "c1")
	ch := nsChannel("c1", "slack")
	conv.UID, ch.UID = "uid-conv-1", "uid-c1"
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}).
		WithObjects(conv, ch).Build()
	backing := commandbusmemory.New()
	bus := backing.Bus()
	q := &OpQueue{Conversations: newTestStore(c), Runs: newTestRuns(c), Registry: NewRegistry(), Bus: bus}
	r := &Router{
		Client: c, Reader: c, Conversations: newTestStore(c), Runs: newTestRuns(c), Blobs: newTestBlobs(c),
		Namespaces: namespace.Namespaces{Control: testNS, Conversations: testNS}, Ops: q, Bus: bus,
	}
	rec, _, err := r.Conversations.Get(context.Background(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	item := state.InputItem{ID: "i1", Type: state.InputTask, Payload: "check the vacuum"}
	if _, err := convinput.Submit(context.Background(), bus, "conv-1", "i1", item); err != nil {
		t.Fatal(err)
	}
	return &attemptFixture{r: r, q: q, backing: backing, conv: rec}
}

// claim takes the input the way GET /work does and returns the Inflight it
// would record.
func (f *attemptFixture) claim(t *testing.T) *state.InflightRun {
	t.Helper()
	kc, ok := f.r.Bus.(commandbus.KeyClaimer)
	if !ok {
		t.Fatal("bus has no ClaimKey")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	task, err := kc.ClaimKey(ctx, convinput.Queue, "conv-1", "pod-a")
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	return &state.InflightRun{
		RunID: "run-" + task.UID[:6], DispatchedAt: time.Now().UTC().Add(-time.Minute),
		TaskUID: task.UID, LeaseToken: task.Lease.Token, Consumer: "pod-a",
	}
}

func (f *attemptFixture) runs(t *testing.T) []state.Run {
	t.Helper()
	runs, err := f.r.Runs.List(context.Background(), "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestFailInputAttemptRecordsTheAttemptNumberAndRetries(t *testing.T) {
	f := newAttemptFixture(t)
	inf := f.claim(t)

	err := f.r.FailInputAttempt(context.Background(), &f.conv, inf, AttemptFailure{Reason: "timeout", Detail: "ran 61 minutes"})
	if err != nil {
		t.Fatal(err)
	}

	runs := f.runs(t)
	if len(runs) != 1 {
		t.Fatalf("want one failed run for the attempt, got %+v", runs)
	}
	got := runs[0]
	if got.Status != "failed" || got.Result != "timed out, attempt 1 of 5" || got.DeliveryTracked {
		t.Fatalf("attempt run = %+v, want a failed, undelivered run reading %q", got, "timed out, attempt 1 of 5")
	}
	if !got.RoutedToParent {
		t.Fatalf("an attempt that will be retried owes a Coordinator's parent nothing: %+v", got)
	}
	if got.StartedAt == nil || !got.StartedAt.Equal(inf.DispatchedAt.Truncate(time.Second)) || got.FinishedAt == nil {
		t.Fatalf("the run must span the dispatch to now: %+v", got)
	}
	task, err := f.r.Bus.GetTask(context.Background(), inf.TaskUID)
	if err != nil || task.State != commandbus.StateRetrying || !strings.Contains(task.Detail, "timeout: ran 61 minutes") {
		t.Fatalf("task = %+v err=%v, want Retrying with the reason and detail", task, err)
	}
	if ops := drain(f.q, "slack"); len(ops) != 0 {
		t.Fatalf("an attempt that will be retried must not notify the person: %d ops", len(ops))
	}
}

func TestFailInputAttemptDeadLettersOnTheLastAttemptAndTellsThePerson(t *testing.T) {
	f := newAttemptFixture(t)
	const attempts = 5
	var lastUID string
	for n := 1; n <= attempts; n++ {
		inf := f.claim(t)
		lastUID = inf.TaskUID
		if err := f.r.FailInputAttempt(context.Background(), &f.conv, inf, AttemptFailure{Reason: "timeout"}); err != nil {
			t.Fatalf("attempt %d: %v", n, err)
		}
		f.backing.Advance(time.Minute) // past the queue's own backoff
	}

	task, err := f.r.Bus.GetTask(context.Background(), lastUID)
	if err != nil || task.State != commandbus.StateDead {
		t.Fatalf("task = %+v err=%v, want Dead after %d attempts", task, err, attempts)
	}
	runs := f.runs(t)
	if len(runs) != attempts+1 {
		t.Fatalf("want %d attempt runs and one final run, got %d: %+v", attempts, len(runs), runs)
	}
	for n := 1; n <= attempts; n++ {
		want := "timed out, attempt " + string(rune('0'+n)) + " of 5"
		if runs[n-1].Result != want {
			t.Fatalf("run %d = %q, want %q", n, runs[n-1].Result, want)
		}
	}
	final := runs[attempts]
	if final.Status != "failed" || final.RoutedToParent || !strings.Contains(final.Result, "not run") ||
		len(final.Inputs) != 1 || final.Inputs[0].Text != "check the vacuum" {
		t.Fatalf("final run = %+v, want a failed run that keeps the input and still owes a parent its result", final)
	}
	ops := drain(f.q, "slack")
	if len(ops) != 1 || ops[0].Message == nil || ops[0].Message.Level != NoticeWarn ||
		!strings.Contains(opBody(ops[0]), "could not be processed") || !strings.Contains(opBody(ops[0]), "5 attempts") {
		t.Fatalf("want one warning to the bound thread, got %d ops: %+v", len(ops), ops)
	}
}

func TestFailInputAttemptImmediateWaitsForNoBackoff(t *testing.T) {
	f := newAttemptFixture(t)
	inf := f.claim(t)
	if err := f.r.FailInputAttempt(context.Background(), &f.conv, inf, AttemptFailure{Reason: ReasonPodGone, Timing: Immediate}); err != nil {
		t.Fatal(err)
	}
	if got := f.runs(t); len(got) != 1 || got[0].Result != "runtime pod gone, attempt 1 of 5" {
		t.Fatalf("runs = %+v", got)
	}
	// No Advance: the input is claimable the moment the pod is judged gone.
	next := f.claim(t)
	if next.TaskUID != inf.TaskUID {
		t.Fatalf("claimed %s, want the released input %s", next.TaskUID, inf.TaskUID)
	}
}

func TestFailInputAttemptRefusesAClaimThatIsNoLongerHeld(t *testing.T) {
	f := newAttemptFixture(t)
	inf := f.claim(t)
	stale := *inf
	stale.LeaseToken = "somebody-elses"

	cases := map[string]*state.InflightRun{
		"wrong token":  &stale,
		"no inflight":  nil,
		"unknown task": {RunID: "r", TaskUID: "ffffffffffffffffffffffff", LeaseToken: "x"},
	}
	for name, held := range cases {
		t.Run(name, func(t *testing.T) {
			err := f.r.FailInputAttempt(context.Background(), &f.conv, held, AttemptFailure{Reason: "timeout"})
			if !errors.Is(err, commandbus.ErrLeaseLost) {
				t.Fatalf("err = %v, want ErrLeaseLost", err)
			}
		})
	}
	if got := f.runs(t); len(got) != 0 {
		t.Fatalf("a claim that is not held must record nothing, got %+v", got)
	}
	task, _ := f.r.Bus.GetTask(context.Background(), inf.TaskUID)
	if task.State != commandbus.StateRunning {
		t.Fatalf("the live claim must be untouched, got %+v", task)
	}
}

func TestFailInputAttemptWithNoBusHoldsNothing(t *testing.T) {
	f := newAttemptFixture(t)
	f.r.Bus = nil
	err := f.r.FailInputAttempt(context.Background(), &f.conv, &state.InflightRun{RunID: "r", TaskUID: "t"}, AttemptFailure{Reason: "timeout"})
	if !errors.Is(err, commandbus.ErrLeaseLost) {
		t.Fatalf("err = %v, want ErrLeaseLost", err)
	}
}

func TestReasonPhraseKeepsAnUnknownReasonAsGiven(t *testing.T) {
	for reason, want := range map[string]string{
		"timeout": "timed out", "cancelled": "cancelled", "harness-exited": "harness exited",
		"run-lost": "run lost", ReasonPodGone: "runtime pod gone", "vendor-quota": "vendor-quota",
	} {
		if got := reasonPhrase(reason); got != want {
			t.Errorf("reasonPhrase(%q) = %q, want %q", reason, got, want)
		}
	}
}

func TestAttemptTextOmitsTheCeilingWhenThereIsNone(t *testing.T) {
	if got := attemptText("timed out", commandbus.Task{Attempt: 3}); got != "timed out, attempt 3" {
		t.Fatalf("got %q", got)
	}
}

// lapseEveryAttempt claims the input and lets the lease lapse unreported, once
// per attempt of the queue: the holder's connection dropped and nobody renewed.
func (f *attemptFixture) lapseEveryAttempt(t *testing.T, attempts int) string {
	t.Helper()
	var uid string
	for n := 1; n <= attempts; n++ {
		uid = f.claim(t).TaskUID
		f.backing.Advance(f.backing.LeaseDuration() + time.Second)
	}
	return uid
}

func TestNoticeDeadInputRecordsTheFinalRunAndTellsThePersonOnce(t *testing.T) {
	f := newAttemptFixture(t)
	uid := f.lapseEveryAttempt(t, 5)
	task, err := f.r.Bus.GetTask(context.Background(), uid)
	if err != nil || task.State != commandbus.StateDead {
		t.Fatalf("task = %+v err=%v, want Dead after five lapsed leases", task, err)
	}

	for pass := 1; pass <= 3; pass++ {
		announced, err := f.r.NoticeDeadInput(context.Background(), &f.conv, task)
		if err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		if announced != (pass == 1) {
			t.Fatalf("pass %d announced = %v, want only the first to announce", pass, announced)
		}
	}
	runs := f.runs(t)
	if len(runs) != 1 {
		t.Fatalf("want exactly one final run however many passes, got %+v", runs)
	}
	final := runs[0]
	if final.Status != "failed" || final.RoutedToParent || final.Result != "not run: run lost on every one of 5 attempts" ||
		len(final.Inputs) != 1 || final.Inputs[0].Text != "check the vacuum" {
		t.Fatalf("final run = %+v, want a failed run naming the lost run and keeping the input", final)
	}
	ops := drain(f.q, "slack")
	if len(ops) != 1 || ops[0].Message == nil || ops[0].Message.Level != NoticeWarn ||
		!strings.Contains(opBody(ops[0]), "could not be processed") || !strings.Contains(opBody(ops[0]), "5 attempts") ||
		!strings.Contains(opBody(ops[0]), "still open") {
		t.Fatalf("want one warning to the bound thread, got %d ops: %+v", len(ops), ops)
	}
}

func TestNoticeDeadInputIgnoresATaskThatIsNotDead(t *testing.T) {
	f := newAttemptFixture(t)
	f.lapseEveryAttempt(t, 2)
	task, err := f.r.Bus.Peek(context.Background(), convinput.Queue, 1)
	if err != nil || len(task) != 1 {
		t.Fatalf("peek = %+v err=%v, want the retrying input", task, err)
	}
	announced, err := f.r.NoticeDeadInput(context.Background(), &f.conv, task[0])
	if err != nil || announced {
		t.Fatalf("announced = %v err=%v, want nothing said about an input still being retried", announced, err)
	}
	if runs := f.runs(t); len(runs) != 0 {
		t.Fatalf("runs = %+v, want none", runs)
	}
}

func TestNoticeDeadInputSaysNothingMoreAfterAReportedLastAttempt(t *testing.T) {
	f := newAttemptFixture(t)
	var uid string
	for n := 1; n <= 5; n++ {
		inf := f.claim(t)
		uid = inf.TaskUID
		if err := f.r.FailInputAttempt(context.Background(), &f.conv, inf, AttemptFailure{Reason: "timeout"}); err != nil {
			t.Fatalf("attempt %d: %v", n, err)
		}
		f.backing.Advance(time.Minute)
	}
	drain(f.q, "slack")
	task, err := f.r.Bus.GetTask(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	before := len(f.runs(t))
	announced, err := f.r.NoticeDeadInput(context.Background(), &f.conv, task)
	if err != nil || announced {
		t.Fatalf("announced = %v err=%v, want the reported failure's own notice to be the only one", announced, err)
	}
	if after := len(f.runs(t)); after != before {
		t.Fatalf("runs went from %d to %d, want no second final run", before, after)
	}
	if ops := drain(f.q, "slack"); len(ops) != 0 {
		t.Fatalf("a second notice was sent: %+v", ops)
	}
}

func TestDeadPhraseShowsAnOtherwiseUnreportedFailureBounded(t *testing.T) {
	long := strings.Repeat("é", maxPhraseDetail+50)
	got := deadPhrase(commandbus.Task{Detail: long})
	if want := "failed (" + strings.Repeat("é", maxPhraseDetail) + "…)"; got != want {
		t.Fatalf("deadPhrase = %q, want the detail cut at %d characters", got, maxPhraseDetail)
	}
	if got := deadPhrase(commandbus.Task{}); got != "run lost" {
		t.Fatalf("deadPhrase with no detail = %q, want %q", got, "run lost")
	}
	if got := finalText("failed (x)", commandbus.Task{Attempt: 1, MaxAttempts: 5}); got != "not run: failed (x), attempt 1 of 5" {
		t.Fatalf("finalText before the last attempt = %q", got)
	}
}
