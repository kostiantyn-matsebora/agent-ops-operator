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

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// taskDoc is one task's record: the whole of its state. It is written by the
// submitter, then by whoever holds the task, one at a time.
type taskDoc struct {
	Task commandbus.Task `json:"task"`
	// Seq is the stream sequence of the task's message: its place in line.
	Seq     uint64 `json:"seq"`
	Subject string `json:"subject,omitempty"`
}

// taskKey is the record key of the latest task of a command id.
func taskKey(q commandbus.Queue, k commandbus.Kind, id commandbus.CommandID) string {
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

var errConflict = errors.New("commandbus/nats: the record changed under this write")

// bucketFor picks the bucket backing rk's record: durable (design
// conversation-inputs-on-convoy-queues, task 2.2) for the family
// durableFamilyTokens names, the shared tasks bucket (bounded by
// DefaultDeadLetterMaxAge*2) for everything else. rk's own first segment is
// always its queue's escaped token — taskKey's own shape, and escapeToken
// never emits a raw "." for anything but the separator between tokens, so
// the first "." is unambiguous. archiveKey wraps that same shape behind a
// "dead." prefix, stripped first.
func (b *Bus) bucketFor(rk string) jetstream.KeyValue {
	body := strings.TrimPrefix(rk, "dead.")
	if i := strings.IndexByte(body, '.'); i >= 0 && b.durableTokens[body[:i]] {
		return b.durable
	}
	return b.tasks
}

func (b *Bus) getDoc(ctx context.Context, rk string) (*taskDoc, uint64, error) {
	e, err := b.bucketFor(rk).Get(ctx, rk)
	if err != nil {
		if errors.Is(err, jetstream.ErrKeyNotFound) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("commandbus/nats: read task: %w", err)
	}
	var d taskDoc
	if err := json.Unmarshal(e.Value(), &d); err != nil {
		return nil, 0, fmt.Errorf("commandbus/nats: decode task %q: %w", rk, err)
	}
	return &d, e.Revision(), nil
}

// putDoc writes a record: create when rev is 0, otherwise an update that holds
// only if the record is still at rev. A lost race is errConflict.
func (b *Bus) putDoc(ctx context.Context, rk string, d taskDoc, rev uint64) (uint64, error) {
	body, err := json.Marshal(d)
	if err != nil {
		return 0, err
	}
	kv := b.bucketFor(rk)
	var next uint64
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
		return 0, fmt.Errorf("commandbus/nats: write task: %w", err)
	}
	b.mirror.apply(rk, d, next)
	return next, nil
}

// viewOf is a task as of now: a lease that has passed reads as a failed
// attempt, and a task still waiting past its TTL as expired. Nothing is
// written; the sweep makes these facts of the record.
func (b *Bus) viewOf(t commandbus.Task, now time.Time) commandbus.Task {
	decl, _ := commandbus.Resolve(b.cfg.inventory, t.Queue, t.Kind)
	if t.State == commandbus.StateRunning && t.Lease != nil && now.After(t.Lease.Until) {
		until := t.Lease.Until
		t.Code, t.Detail, t.Lease, t.UpdatedAt = commandbus.CodeUnavailable, "lease lapsed", nil, until
		// MaxAttempts of zero is the conversation input family's own "never
		// ends in the dead-letter drop" (design
		// conversation-inputs-on-convoy-queues, D1), the same convention
		// entrylog's own lapse() mirrors for the memory backend.
		if decl.Policy.DeliveryTTL <= 0 && (t.MaxAttempts <= 0 || t.Attempt < t.MaxAttempts) {
			t.State, t.NotBefore = commandbus.StateRetrying, until
		} else {
			t.State, t.DeadAt, t.ParkedUntil = commandbus.StateDead, until, until.Add(decl.Policy.ParkCoolOff)
		}
	}
	if ttl := decl.Policy.TTL; ttl > 0 && (t.State == commandbus.StateQueued || t.State == commandbus.StateRetrying) {
		if deadline := t.SubmittedAt.Add(ttl); now.After(deadline) {
			t.State, t.UpdatedAt = commandbus.StateExpired, deadline
		}
	}
	return t
}

func claimable(t commandbus.Task, now time.Time) bool {
	switch t.State {
	case commandbus.StateQueued:
		return true
	case commandbus.StateRetrying:
		return !t.NotBefore.After(now)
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
	mu    sync.RWMutex
	docs  map[string]mirrored
	ready chan struct{}
	once  sync.Once
	wake  chan struct{}
	// readyCount counts how many of the watches this mirror runs have
	// delivered their own first "caught up" signal; ready closes once every
	// one of them has (wantReady), not just the first.
	readyCount atomic.Int64
	wantReady  int64
	// appliedTasks and appliedDurable are each one watch's own highest stream
	// sequence delivered so far, which is how a listing knows the cache has
	// caught up with a given write to THAT bucket — two independent streams
	// (design conversation-inputs-on-convoy-queues, task 2.2) have two
	// independent sequence spaces, so fresh (bus.go) checks each on its own
	// rather than merging them into one meaningless maximum.
	appliedTasks, appliedDurable atomic.Uint64
}

func newTaskMirror(watches int) *taskMirror {
	return &taskMirror{
		docs: map[string]mirrored{}, ready: make(chan struct{}), wake: make(chan struct{}),
		wantReady: int64(watches),
	}
}

func (m *taskMirror) apply(key string, d taskDoc, rev uint64) {
	m.mu.Lock()
	if cur, ok := m.docs[key]; !ok || rev >= cur.rev {
		m.docs[key] = mirrored{doc: d, rev: rev, key: key}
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

func (m *taskMirror) waitReady(ctx context.Context) error {
	select {
	case <-m.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// run keeps the cache fed from kv until ctx ends, restarting a watch that
// ends. applied is THIS watch's own progress marker (appliedTasks or
// appliedDurable) — the caller picks it, so one taskMirror can run several
// watches, each over its own bucket, into the same docs map.
func (m *taskMirror) run(ctx context.Context, kv jetstream.KeyValue, applied *atomic.Uint64) {
	for ctx.Err() == nil {
		w, err := kv.WatchAll(ctx)
		if err == nil {
			m.feed(ctx, w, applied)
			_ = w.Stop()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (m *taskMirror) feed(ctx context.Context, w jetstream.KeyWatcher, applied *atomic.Uint64) {
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-w.Updates():
			if !ok {
				return
			}
			if e == nil {
				m.markOneReady()
				continue
			}
			m.applyUpdate(e, applied)
		}
	}
}

// markOneReady counts this watch's own first "caught up" signal (WatchAll's
// nil entry) and closes ready once every watch this mirror runs has
// delivered one (wantReady) — not just the first.
func (m *taskMirror) markOneReady() {
	if m.readyCount.Add(1) >= m.wantReady {
		m.once.Do(func() { close(m.ready) })
	}
}

// applyUpdate folds one watch entry into the cache and advances applied,
// THIS watch's own progress marker, past its revision.
func (m *taskMirror) applyUpdate(e jetstream.KeyValueEntry, applied *atomic.Uint64) {
	if e.Operation() != jetstream.KeyValuePut {
		m.remove(e.Key(), e.Revision())
	} else {
		var d taskDoc
		if json.Unmarshal(e.Value(), &d) == nil {
			m.apply(e.Key(), d, e.Revision())
		}
	}
	for cur := applied.Load(); e.Revision() > cur && !applied.CompareAndSwap(cur, e.Revision()); cur = applied.Load() {
		// retry: another watch update raced this CAS, loop to re-read cur
	}
}

// queueDocs lists the records of a queue, in line order.
func (m *taskMirror) queueDocs(queue commandbus.Queue) []mirrored {
	m.mu.RLock()
	var out []mirrored
	for _, d := range m.docs {
		if d.doc.Task.Queue == queue {
			out = append(out, d)
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].doc.Seq < out[j].doc.Seq })
	return out
}

func (m *taskMirror) all() []mirrored {
	m.mu.RLock()
	out := make([]mirrored, 0, len(m.docs))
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
func (b *Bus) eligible(queue commandbus.Queue, now time.Time, limit int) []mirrored {
	closed := map[commandbus.Key]bool{}
	var out []mirrored
	for _, d := range b.mirror.queueDocs(queue) {
		t := b.viewOf(d.doc.Task, now)
		if t.State.Settled() || closed[t.Key] {
			continue
		}
		closed[t.Key] = true
		if claimable(t, now) {
			d.doc.Task = t
			out = append(out, d)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

// fresh waits, a bounded time, until the cache has seen every write BOTH
// task-records streams held when this was called, so a listing includes
// what other replicas wrote a moment ago, whichever bucket it landed in
// (design conversation-inputs-on-convoy-queues, task 2.2). It never holds up
// Submit, Claim, Settle or Fail, which read the record itself, and it gives
// up quietly: a listing may be a little stale, and is never refused.
func (b *Bus) fresh(ctx context.Context) {
	b.freshStream(ctx, b.tasksStream, &b.mirror.appliedTasks)
	b.freshStream(ctx, b.durableStream, &b.mirror.appliedDurable)
}

// freshStream is fresh's own wait for one stream: up to 2 seconds, giving up
// quietly past it or past ctx, exactly like fresh's own doc comment.
func (b *Bus) freshStream(ctx context.Context, stream string, applied *atomic.Uint64) {
	s, err := b.js.Stream(ctx, stream)
	if err != nil {
		return
	}
	info, err := s.Info(ctx)
	if err != nil {
		return
	}
	target := info.State.LastSeq
	deadline := time.Now().Add(2 * time.Second)
	for applied.Load() < target && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-b.mirror.waiter():
		case <-time.After(20 * time.Millisecond):
		}
	}
}
