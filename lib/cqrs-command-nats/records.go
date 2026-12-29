package nats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/nats-io/nuid"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

// taskDoc is one task's record: the whole of its state. It is written by the
// submitter, then by whoever holds the task, one at a time.
type taskDoc struct {
	Task command.Task `json:"task"`
	// Seq is the sequence of the task's message in the one message stream every
	// queue shares, so it is comparable across the record buckets: its place in line.
	Seq     uint64 `json:"seq"`
	Subject string `json:"subject,omitempty"`
}

// taskKey is the record key of the latest task of a command id.
func taskKey(q command.Queue, k command.Kind, id command.CommandID) string {
	return escapeToken(string(q)) + "." + escapeToken(string(k)) + "." + escapeToken(string(id))
}

// archiveKey is where a task that a newer task of its command id replaced is
// kept, so it still reads back by its uid.
func archiveKey(uid string) string { return "dead." + uid }

// newUID makes a task's identity: the key it is recorded under, then a nonce.
func newUID(rk string) string { return rk + "." + nuid.Next() }

// keyOfUID recovers the record key from a uid.
func keyOfUID(uid string) (string, bool) {
	i := strings.LastIndexByte(uid, '.')
	if i <= 0 {
		return "", false
	}
	return uid[:i], true
}

var errConflict = errors.New("cqrs-command-nats: the record changed under this write")

func (b *Transport) getDoc(ctx context.Context, rk string) (*taskDoc, uint64, error) {
	e, err := b.bucketOfKey(rk).kv.Get(ctx, rk)
	if err != nil {
		if errors.Is(err, jetstream.ErrKeyNotFound) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("cqrs-command-nats: read task: %w", err)
	}
	var d taskDoc
	if err := json.Unmarshal(e.Value(), &d); err != nil {
		return nil, 0, fmt.Errorf("cqrs-command-nats: decode task %q: %w", rk, err)
	}
	return &d, e.Revision(), nil
}

// putDoc writes a record: create when rev is 0, otherwise an update that holds
// only if the record is still at rev. A lost race is errConflict.
func (b *Transport) putDoc(ctx context.Context, rk string, d taskDoc, rev uint64) (uint64, error) {
	body, err := json.Marshal(d)
	if err != nil {
		return 0, fmt.Errorf("cqrs-command-nats: encode task %q: %w", rk, err)
	}
	var next uint64
	kv := b.bucketOfKey(rk).kv
	if rev == 0 {
		next, err = kv.Create(ctx, rk, body)
	} else {
		next, err = kv.Update(ctx, rk, body, rev)
	}
	if err != nil {
		var api *jetstream.APIError
		if errors.Is(err, jetstream.ErrKeyExists) || (errors.As(err, &api) && api.ErrorCode == jetstream.JSErrCodeStreamWrongLastSequence) {
			return 0, errConflict
		}
		return 0, fmt.Errorf("cqrs-command-nats: write task: %w", err)
	}
	b.mirror.apply(rk, d, next)
	return next, nil
}

// viewOf is a task as of now: a lease that has passed reads as a failed
// attempt, and a task still waiting past its TTL as expired. Nothing is
// written; the sweep makes these facts of the record.
func (b *Transport) viewOf(t command.Task, now time.Time) command.Task {
	decl, _ := command.Resolve(b.cfg.inventory, t.Queue, t.Kind)
	if t.State == command.StateRunning && t.Lease != nil && now.After(t.Lease.Until) {
		until := t.Lease.Until
		t.Code, t.Detail, t.Lease, t.UpdatedAt = command.CodeUnavailable, "lease lapsed", nil, until
		if decl.Policy.DeliveryTTL <= 0 && (decl.Policy.NeverDrop || t.Attempt < t.MaxAttempts) {
			t.State, t.NotBefore = command.StateRetrying, until
		} else {
			t.State, t.DeadAt, t.ParkedUntil = command.StateDead, until, until.Add(decl.Policy.ParkCoolOff)
		}
	}
	if ttl := decl.Policy.TTL; ttl > 0 && (t.State == command.StateQueued || t.State == command.StateRetrying) {
		if deadline := t.SubmittedAt.Add(ttl); now.After(deadline) {
			t.State, t.UpdatedAt = command.StateExpired, deadline
		}
	}
	return t
}

func claimable(t command.Task, now time.Time) bool {
	switch t.State {
	case command.StateQueued:
		return true
	case command.StateRetrying:
		return !t.NotBefore.After(now)
	case command.StateRunning, command.StateSucceeded, command.StateDead, command.StateExpired:
		return false
	}
	return false
}

// mirrored is a record with the revision it was seen at.
type mirrored struct {
	doc taskDoc
	rev uint64
	key string
}

// taskMirror is a read cache of the task records, fed by a watch. It answers
// listings only: Submit, Claim, Settle and Fail read and write the record
// itself, so a lagging cache never holds up work. A process's own writes are
// applied at once, so it reads what it wrote.
type taskMirror struct {
	mu   sync.RWMutex
	docs map[string]*mirrored
	wake chan struct{}
	// delayNanos simulates a lagging watch: feed waits this long before
	// absorbing an update it received. Zero in production; set only by this
	// package's own tests (setDelay), to reproduce #619's CI flake
	// deterministically instead of racing real load for it.
	delayNanos atomic.Int64
}

func newTaskMirror() *taskMirror {
	return &taskMirror{docs: map[string]*mirrored{}, wake: make(chan struct{})}
}

// setDelay sets the lag feed waits before absorbing its next update. Test-only.
func (m *taskMirror) setDelay(d time.Duration) { m.delayNanos.Store(int64(d)) }

func (m *taskMirror) delay() time.Duration { return time.Duration(m.delayNanos.Load()) }

// recordBucket is one bucket of task records and what the mirror knows of it.
// Every bucket has its own stream, so its own sequence: applied is the highest
// one the watch has delivered, which is how a listing knows the cache has
// caught up with a given write to THAT bucket.
type recordBucket struct {
	kv      jetstream.KeyValue
	stream  string
	ready   chan struct{}
	once    sync.Once
	applied atomic.Uint64
}

func newRecordBucket(kv jetstream.KeyValue, name string) *recordBucket {
	return &recordBucket{kv: kv, stream: "KV_" + name, ready: make(chan struct{})}
}

func (rb *recordBucket) waitReady(ctx context.Context) error {
	select {
	case <-rb.ready:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("cqrs-command-nats: waiting for the task mirror of %q: %w", rb.stream, ctx.Err())
	}
}

// markApplied raises the highest delivered stream sequence to rev.
func (rb *recordBucket) markApplied(rev uint64) {
	for cur := rb.applied.Load(); rev > cur && !rb.applied.CompareAndSwap(cur, rev); cur = rb.applied.Load() {
	}
}

func (m *taskMirror) apply(key string, d taskDoc, rev uint64) {
	m.mu.Lock()
	if cur, ok := m.docs[key]; !ok || rev >= cur.rev {
		m.docs[key] = &mirrored{doc: d, rev: rev, key: key}
	}
	close(m.wake)
	m.wake = make(chan struct{})
	m.mu.Unlock()
}

func (m *taskMirror) remove(key string, rev uint64) {
	m.mu.Lock()
	if cur, ok := m.docs[key]; ok && rev >= cur.rev {
		delete(m.docs, key)
	}
	close(m.wake)
	m.wake = make(chan struct{})
	m.mu.Unlock()
}

func (m *taskMirror) waiter() <-chan struct{} {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.wake
}

// run keeps the cache fed until ctx ends, restarting a watch that ends.
func (m *taskMirror) run(ctx context.Context, rb *recordBucket) {
	for ctx.Err() == nil {
		w, err := rb.kv.WatchAll(ctx)
		if err == nil {
			m.feed(ctx, w, rb)
			_ = w.Stop()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (m *taskMirror) feed(ctx context.Context, w jetstream.KeyWatcher, rb *recordBucket) {
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-w.Updates():
			if !ok {
				return
			}
			if e == nil {
				rb.once.Do(func() { close(rb.ready) })
				continue
			}
			if d := m.delay(); d > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(d):
				}
			}
			// markApplied runs BEFORE absorb wakes a fresh() waiter: #619 traced a
			// flake to the reverse order, where a waiter could wake on the stale
			// applied value this very update was about to raise, see nothing new,
			// and fall back to the 20ms poll — never wrong, but needless latency
			// this fence removes instead of leaving it to the fallback.
			rb.markApplied(e.Revision())
			m.absorb(e)
		}
	}
}

// absorb applies one watched entry to the cache.
func (m *taskMirror) absorb(e jetstream.KeyValueEntry) {
	if e.Operation() != jetstream.KeyValuePut {
		m.remove(e.Key(), e.Revision())
		return
	}
	var d taskDoc
	if json.Unmarshal(e.Value(), &d) == nil {
		m.apply(e.Key(), d, e.Revision())
	}
}

// queueDocs lists the records of a queue, in line order.
func (m *taskMirror) queueDocs(queue command.Queue) []*mirrored {
	m.mu.RLock()
	var out []*mirrored
	for _, d := range m.docs {
		if d.doc.Task.Queue == queue {
			out = append(out, d)
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].doc.Seq < out[j].doc.Seq })
	return out
}

func (m *taskMirror) all() []*mirrored {
	m.mu.RLock()
	out := make([]*mirrored, 0, len(m.docs))
	for _, d := range m.docs {
		out = append(out, d)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].doc.Seq < out[j].doc.Seq })
	return out
}

// eligible lists up to limit tasks of a hand-over queue that may be handed out
// now, oldest first: waiting, or retrying with its delay over, and with no
// earlier task of the same key unsettled. A task being held, or waiting out a
// delay, keeps its key closed behind it.
func (b *Transport) eligible(queue command.Queue, now time.Time, limit int) []*mirrored {
	closed := map[command.Key]bool{}
	var out []*mirrored
	for _, d := range b.mirror.queueDocs(queue) {
		t := b.viewOf(d.doc.Task, now)
		if t.State.Settled() || closed[t.Key] {
			continue
		}
		closed[t.Key] = true
		if claimable(t, now) {
			c := *d
			c.doc.Task = t
			out = append(out, &c)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

// freshWaitBudget bounds fresh()'s wait for a bucket's mirror to catch up to
// its current LastSeq. #619 traced a CI flake to this budget running out
// while the watch was still catching up on an ordinary backlog of a few
// writes, not a genuine outage: long enough to absorb one watch reconnect
// (run's own 1s backoff, then the replay of a rebuilt watch) under load,
// named rather than left as the literal that flaked.
const freshWaitBudget = 5 * time.Second

// fresh waits, a bounded time, until the cache has seen every write the
// buckets held when this was called, so a listing includes what other replicas
// wrote a moment ago. It never holds up Submit, Claim, Settle or Fail, which
// read the record itself, and it gives up quietly: a listing may be a little
// stale, and is never refused.
// The buckets are waited on together, so the bound is one wait, never one per
// bucket.
func (b *Transport) fresh(ctx context.Context) {
	var wg sync.WaitGroup
	for _, rb := range b.buckets() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.freshBucket(ctx, rb)
		}()
	}
	wg.Wait()
}

func (b *Transport) freshBucket(ctx context.Context, rb *recordBucket) {
	s, err := b.js.Stream(ctx, rb.stream)
	if err != nil {
		return
	}
	info, err := s.Info(ctx)
	if err != nil {
		return
	}
	target := info.State.LastSeq
	deadline := time.Now().Add(freshWaitBudget)
	for rb.applied.Load() < target && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-b.mirror.waiter():
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// buckets lists the record buckets this bus keeps: the shared one, and the
// no-age-limit one when a declaration needs it.
func (b *Transport) buckets() []*recordBucket {
	if b.inputs == nil {
		return []*recordBucket{b.shared}
	}
	return []*recordBucket{b.shared, b.inputs}
}

// bucketOfKey is the bucket a record key lives in. A key starts with its
// queue's escaped name, and a NeverDrop queue's records are kept in the bucket
// that no age limit can empty; every other key, including an archived dead
// task's, is in the shared one. The prefix is read up to the first
// dot, and escapeToken escapes every dot, so it is exactly the escaped queue
// (the key taskKey writes). An archived task is a lookup by uid only: the
// replacing task is the queue's record, so a lapsed archive loses no input.
func (b *Transport) bucketOfKey(rk string) *recordBucket {
	if b.inputs != nil {
		if i := strings.IndexByte(rk, '.'); i > 0 && b.durable[rk[:i]] {
			return b.inputs
		}
	}
	return b.shared
}
