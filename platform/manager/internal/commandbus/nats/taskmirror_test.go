package nats

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// fakeKVEntry is a minimal jetstream.KeyValueEntry, letting applyUpdate's
// CAS retry loop be driven directly, with no real NATS server: only
// Key/Revision/Operation matter to the Delete branch applyUpdate takes
// here, so everything else is zero-valued.
type fakeKVEntry struct {
	key string
	rev uint64
}

func (e fakeKVEntry) Bucket() string                  { return "" }
func (e fakeKVEntry) Key() string                     { return e.key }
func (e fakeKVEntry) Value() []byte                   { return nil }
func (e fakeKVEntry) Revision() uint64                { return e.rev }
func (e fakeKVEntry) Created() time.Time              { return time.Time{} }
func (e fakeKVEntry) Delta() uint64                   { return 0 }
func (e fakeKVEntry) Operation() jetstream.KeyValueOp { return jetstream.KeyValueDelete }

// TestApplyUpdateAdvancesAppliedUnderRacingWriters covers applyUpdate's own
// CAS retry loop (the lines inside its "for ... !CompareAndSwap" body): with
// many goroutines racing to advance one shared applied counter to their own
// (higher) revision, at least one of them must lose its first
// compare-and-swap to another that got there first, and loop to re-read the
// new value rather than give up or clobber it — the final value must be the
// highest revision any of them saw, never anything lower.
func TestApplyUpdateAdvancesAppliedUnderRacingWriters(t *testing.T) {
	m := newTaskMirror(1)
	var applied atomic.Uint64
	var next atomic.Uint64

	const goroutines, perGoroutine = 16, 20000
	var start sync.WaitGroup
	start.Add(1)
	var done sync.WaitGroup
	done.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func() {
			defer done.Done()
			start.Wait()
			for i := 0; i < perGoroutine; i++ {
				rev := next.Add(1)
				m.applyUpdate(fakeKVEntry{key: "k", rev: rev}, &applied)
			}
		}()
	}
	start.Done()
	done.Wait()

	want := next.Load()
	if got := applied.Load(); got != want {
		t.Fatalf("applied = %d, want %d (the highest revision any writer raced to)", got, want)
	}
}
