package reconcilers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// recordingQueue keeps every request in the order it was added.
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

func waitForNames(t *testing.T, q *recordingQueue, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		q.mu.Lock()
		for _, r := range q.got {
			if r.Name == want {
				q.mu.Unlock()
				return
			}
		}
		q.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no request for %q within the deadline", want)
}

// A relist that fails once must be repeated: the watch never replays a record
// that already existed when it opened, so a dropped list would leave it
// unreconciled for the life of the process.
func TestFeedRetriesAFailedInitialList(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	lists := 0
	f := Feed[int]{
		What: "thing",
		Open: func(ctx context.Context, _ state.Revision) (<-chan int, error) {
			ch := make(chan int)
			go func() { <-ctx.Done(); close(ch) }()
			return ch, nil
		},
		Describe: func(int) (state.Key, state.Revision, bool) { return "", "", true },
		List: func(context.Context) ([]state.Key, error) {
			mu.Lock()
			defer mu.Unlock()
			lists++
			if lists == 1 {
				return nil, errors.New("store unavailable")
			}
			return []state.Key{"early"}, nil
		},
		Request: func(k state.Key) reconcile.Request {
			return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "ns", Name: string(k)}}
		},
	}
	q := &recordingQueue{}
	go f.Pump(ctx, q)
	waitForNames(t, q, "early")
	mu.Lock()
	defer mu.Unlock()
	if lists != 2 {
		t.Fatalf("list called %d times, want 2 (one failure, one retry)", lists)
	}
}

func TestFeedStopsRetryingTheListWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := Feed[int]{What: "thing", List: func(context.Context) ([]state.Key, error) { return nil, errors.New("down") }}
	done := make(chan struct{})
	go func() { f.enqueueAll(ctx, &recordingQueue{}); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("enqueueAll outlived its context")
	}
}
