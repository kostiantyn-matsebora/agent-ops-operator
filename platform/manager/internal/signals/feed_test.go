package signals

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
	signalstore "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/trigger"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// The Signal reconciler's event source is the Signals collection's feed, the way the
// Conversation reconciler's is the Conversations collection's: a signal that exists when the
// controller starts is reconciled, and each later create, update and delete
// reaches the queue in the order the store made them.
func TestSignalFeedDeliversTheLifecycleInOrder(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&agentopsv1alpha1.Signal{}).Build()
	owned, _, err := signalstore.OpenKube(c, kernel.Namespaces{Control: "ns-a", Conversations: "ns-a"})
	if err != nil {
		t.Fatal(err)
	}
	store := owned.Signals
	r := &trigger.Signal{Feed: signalFeed(store), Namespace: "ns-a"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mk := func(name string) state.Revision {
		_, rev, err := store.Create(ctx, state.Key(name), signalstore.SignalRecord{SourceRef: "src", InitiationID: name})
		if err != nil {
			t.Fatal(err)
		}
		return rev
	}
	mk("early")
	q := &recordingQueue{}
	if err := r.StartFeed(ctx, q); err != nil {
		t.Fatal(err)
	}
	waitForNames(t, q, "early") // the initial list

	rev := mk("a")
	waitForNames(t, q, "early", "a")
	if _, err := store.Update(ctx, "a", rev, signalstore.SignalRecord{Phase: phase.Pending, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	mk("b")
	waitForNames(t, q, "early", "a", "b")
	if err := store.Delete(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	waitForNames(t, q, "early", "a", "b", "a")
	for _, req := range q.got {
		if req.Namespace != "ns-a" {
			t.Fatalf("a request must carry the store's namespace, got %+v", req)
		}
	}
}

// signalFeedStub is a Signals collection whose Watch is scripted.
type signalFeedStub struct {
	state.Expiring[signalstore.SignalRecord]
	mu     sync.Mutex
	steps  []func() (<-chan state.Event[signalstore.SignalRecord], error)
	resume []state.Revision
}

func (f *signalFeedStub) Watch(_ context.Context, resume state.Revision) (<-chan state.Event[signalstore.SignalRecord], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resume = append(f.resume, resume)
	if len(f.steps) == 0 {
		return nil, errors.New("no more scripted watches")
	}
	step := f.steps[0]
	f.steps = f.steps[1:]
	return step()
}

func (f *signalFeedStub) List(context.Context, state.Index[signalstore.SignalRecord], string) ([]signalstore.SignalRecord, error) {
	return nil, nil
}

func (f *signalFeedStub) seen() []state.Revision {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]state.Revision(nil), f.resume...)
}

func signalEventsThenClose(evs ...state.Event[signalstore.SignalRecord]) func() (<-chan state.Event[signalstore.SignalRecord], error) {
	return func() (<-chan state.Event[signalstore.SignalRecord], error) {
		ch := make(chan state.Event[signalstore.SignalRecord], len(evs))
		for _, ev := range evs {
			ch <- ev
		}
		close(ch)
		return ch, nil
	}
}

func waitForSignalResumes(t *testing.T, f *signalFeedStub, n int) []state.Revision {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if got := f.seen(); len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("watch opened %v times, want %d", f.seen(), n)
	return nil
}

// The signal feed resumes from the last revision it saw, drops a resume point
// the store rejects and relists, and treats a bookmark as a resume point only.
func TestSignalFeedResumesClearsARejectedPointAndFollowsBookmarks(t *testing.T) {
	stub := &signalFeedStub{steps: []func() (<-chan state.Event[signalstore.SignalRecord], error){
		signalEventsThenClose(state.Event[signalstore.SignalRecord]{Type: state.EventPut, Key: "a", Resume: "5"},
			state.Event[signalstore.SignalRecord]{Type: state.EventBookmark, Resume: "9"}),
		func() (<-chan state.Event[signalstore.SignalRecord], error) {
			return nil, errors.New("too old resource version")
		},
		signalEventsThenClose(),
	}}
	r := &trigger.Signal{Feed: signalFeed(stub), Namespace: "ns-a"}
	q := &recordingQueue{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.StartFeed(ctx, q); err != nil {
		t.Fatal(err)
	}
	got := waitForSignalResumes(t, stub, 3)
	if got[0] != "" || got[1] != "9" || got[2] != "" {
		t.Fatalf("resume points = %q, want [\"\" \"9\" \"\"]", got[:3])
	}
	if names := q.names(); len(names) != 1 || names[0] != "a" {
		t.Fatalf("only the put enqueues, got %v", names)
	}
}

// recordingQueue keeps every request in the order it was added. The real queue
// collapses a key already waiting, which would hide the sequence these tests
// are about.
type recordingQueue struct {
	workqueue.TypedRateLimitingInterface[reconcile.Request]
	mu  sync.Mutex
	got []reconcile.Request
}

func (q *recordingQueue) Add(r reconcile.Request) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.got = append(q.got, r)
}

func (q *recordingQueue) names() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []string
	for _, r := range q.got {
		if n := len(out); n == 0 || out[n-1] != r.Name { // the two-write create repeats a key
			out = append(out, r.Name)
		}
	}
	return out
}

func waitForNames(t *testing.T, q *recordingQueue, want ...string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got := q.names()
		if len(got) >= len(want) {
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("feed order = %v, want %v", got, want)
				}
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("feed delivered %v, want %v", q.names(), want)
}
