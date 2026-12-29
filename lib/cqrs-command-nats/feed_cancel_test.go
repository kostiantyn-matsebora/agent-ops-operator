package nats

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// fakeKVEntry is a minimal jetstream.KeyValueEntry, enough to drive feed's
// absorb path without a real NATS server.
type fakeKVEntry struct {
	key string
	rev uint64
}

func (e fakeKVEntry) Bucket() string                  { return "fake" }
func (e fakeKVEntry) Key() string                     { return e.key }
func (e fakeKVEntry) Value() []byte                   { return nil }
func (e fakeKVEntry) Revision() uint64                { return e.rev }
func (e fakeKVEntry) Created() time.Time              { return time.Time{} }
func (e fakeKVEntry) Delta() uint64                   { return 0 }
func (e fakeKVEntry) Operation() jetstream.KeyValueOp { return jetstream.KeyValueDelete }

// fakeKeyWatcher is a minimal jetstream.KeyWatcher backed by an unbuffered
// channel, so a send on updates only completes once feed's own select has
// taken it — the handshake a test needs to know feed is past the outer
// select and about to evaluate the injected delay, without sleeping to
// guess at it.
type fakeKeyWatcher struct {
	updates chan jetstream.KeyValueEntry
}

func newFakeKeyWatcher() *fakeKeyWatcher {
	return &fakeKeyWatcher{updates: make(chan jetstream.KeyValueEntry)}
}

func (w *fakeKeyWatcher) Updates() <-chan jetstream.KeyValueEntry { return w.updates }
func (w *fakeKeyWatcher) Stop() error                             { return nil }

// TestFeedReturnsOnContextDoneDuringInjectedDelay pins #619's delay fence at
// the point it is most likely to regress: feed's own select between
// ctx.Done() and the injected time.After(d), reached only once an update has
// already been read and is waiting to be absorbed. A context cancelled while
// that wait is outstanding must end feed through its Done() arm, promptly,
// never by riding out the full delay.
func TestFeedReturnsOnContextDoneDuringInjectedDelay(t *testing.T) {
	t.Helper()

	m := newTaskMirror()
	const delay = 2 * time.Second
	m.setDelay(delay)

	rb := newRecordBucket(nil, "fake-feed-cancel")
	w := newFakeKeyWatcher()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	done := make(chan struct{})
	go func() {
		m.feed(ctx, w, rb)
		close(done)
	}()

	// Blocks until feed's outer select has taken this entry — at that point
	// feed is guaranteed to be about to enter its delay select, since ctx is
	// not yet cancelled and no other case could have fired instead.
	w.updates <- fakeKVEntry{key: "k", rev: 1}

	cancel()

	select {
	case <-done:
	case <-time.After(delay / 2):
		t.Fatal("feed did not return promptly after ctx was cancelled during the injected delay; it appears to have waited out time.After(d) instead")
	}
}
