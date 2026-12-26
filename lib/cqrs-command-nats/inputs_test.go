package nats

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

func openInputsBus(t *testing.T, scope string, opts ...Option) *Transport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	bus, err := Open(ctx, testConn, scope, append([]Option{WithSweepInterval(time.Hour)}, opts...)...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(bus.Close)
	return bus
}

func submitTo(t *testing.T, bus *Transport, q command.Queue, id string, key command.Key) command.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	task, err := bus.Submit(ctx, command.SubmitRequest{Queue: q, CommandID: command.CommandID(id), Key: key, Payload: []byte(id)})
	if err != nil {
		t.Fatalf("Submit %s: %v", id, err)
	}
	return task
}

// The input family's records live in a bucket with no age limit, apart from the
// shared bucket whose age limit is the whole bucket's: a record left past the
// shared bucket's retention is gone there and still waiting here.
func TestAnInputOutlivesTheSharedRecordsBucketRetention(t *testing.T) {
	scope := newScope(t)
	// The shared bucket keeps a record twice the dead-letter age: one second.
	bus := openInputsBus(t, scope, WithDeadLetterRetention(500*time.Millisecond, 100))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	other := submitTo(t, bus, command.QueueConversation, "cmd-other", "key-other")
	input := submitTo(t, bus, command.QueueConversationInput, "cmd-input", "conv-a")
	// Poll until the shared bucket has aged the other queue's record out.
	var doc *taskDoc
	var err error
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		d, _, gerr := bus.getDoc(ctx, taskKeyOf(other))
		doc, err = d, gerr
		if gerr != nil || d == nil || time.Now().After(deadline) {
			break
		}
	}
	if err != nil || doc != nil {
		t.Fatalf("a record of another queue is still in the shared bucket past its retention: %+v, %v", doc, err)
	}
	got, err := bus.GetTask(ctx, input.UID)
	if err != nil || got.State != command.StateQueued {
		t.Fatalf("the input after the shared retention = %+v, %v, want it waiting", got, err)
	}
	claimed, err := bus.ClaimKey(ctx, command.QueueConversationInput, "conv-a", "pod")
	if err != nil || claimed.UID != input.UID {
		t.Fatalf("ClaimKey = %+v, %v, want the input %s", claimed, err, input.UID)
	}
	assertBucketAgeLimit(ctx, t, bus)
}

func taskKeyOf(t command.Task) string { return taskKey(t.Queue, t.Kind, t.CommandID) }

// assertBucketAgeLimit pins the two buckets' configuration: the shared one ages
// its records out, the input family's never does.
func assertBucketAgeLimit(ctx context.Context, t *testing.T, bus *Transport) {
	t.Helper()
	for _, c := range []struct {
		rb       *recordBucket
		wantZero bool
	}{{bus.shared, false}, {bus.inputs, true}} {
		s, err := bus.js.Stream(ctx, c.rb.stream)
		if err != nil {
			t.Fatalf("Stream %s: %v", c.rb.stream, err)
		}
		if age := s.CachedInfo().Config.MaxAge; (age == 0) != c.wantZero {
			t.Fatalf("bucket %s max age = %v, want zero = %v", c.rb.stream, age, c.wantZero)
		}
	}
}

// An inventory with no NeverDrop declaration creates no second bucket, so an
// install that never declares one needs no metadata change.
func TestNoInputsBucketWithoutADurableDeclaration(t *testing.T) {
	scope := newScope(t)
	var inv []command.Declaration
	for _, d := range command.DefaultInventory() {
		if !d.Policy.NeverDrop {
			inv = append(inv, d)
		}
	}
	bus := openInputsBus(t, scope, WithInventory(inv))
	if bus.inputs != nil {
		t.Fatalf("an inputs bucket was opened with no NeverDrop declaration")
	}
	ctx := context.Background()
	if _, err := testConn.js.KeyValue(ctx, bucketName(scope, inputsBucketBase)); !errors.Is(err, jetstream.ErrBucketNotFound) {
		t.Fatalf("the inputs bucket exists without a declaration: %v", err)
	}
}

// A queue routed as a regular queue has no per-key subject: a claim or a purge
// by key is refused, never answered with another key's message.
func TestKeyOperationsRefuseARegularQueue(t *testing.T) {
	bus := openInputsBus(t, newScope(t), WithRouting(func(string) Mode { return ModeRegular }))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := bus.ClaimKey(ctx, command.QueueConversation, "k", "c"); !errors.Is(err, command.ErrInvalidRequest) {
		t.Fatalf("ClaimKey on a regular queue = %v, want ErrInvalidRequest", err)
	}
	if err := bus.Purge(ctx, command.QueueConversation, "k"); !errors.Is(err, command.ErrInvalidRequest) {
		t.Fatalf("Purge on a regular queue = %v, want ErrInvalidRequest", err)
	}
	if _, err := bus.WaitingKey(ctx, command.QueueConversation, "k", 1); !errors.Is(err, command.ErrInvalidRequest) {
		t.Fatalf("WaitingKey on a regular queue = %v, want ErrInvalidRequest", err)
	}
}

func TestKeyOperationsRefuseABadRequest(t *testing.T) {
	bus := openInputsBus(t, newScope(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := bus.ClaimKey(ctx, command.QueueConversationInput, "", "c"); !errors.Is(err, command.ErrInvalidRequest) {
		t.Fatalf("ClaimKey with no key = %v, want ErrInvalidRequest", err)
	}
	if err := bus.Purge(ctx, command.QueueConversationInput, ""); !errors.Is(err, command.ErrInvalidRequest) {
		t.Fatalf("Purge with no key = %v, want ErrInvalidRequest", err)
	}
	if err := bus.Purge(ctx, "no.such.queue", "k"); !errors.Is(err, command.ErrUnknownQueue) {
		t.Fatalf("Purge of an undeclared queue = %v, want ErrUnknownQueue", err)
	}
	if _, err := bus.ClaimKey(ctx, "no.such.queue", "k", "c"); !errors.Is(err, command.ErrUnknownQueue) {
		t.Fatalf("ClaimKey of an undeclared queue = %v, want ErrUnknownQueue", err)
	}
}

// A purge removes the key's convoy queue (registry entry and consumer) and its
// stream messages and leaves another key's whole.
func TestPurgeRemovesTheKeysConvoyQueueAndNoOtherKeys(t *testing.T) {
	bus := openInputsBus(t, newScope(t))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	q := command.QueueConversationInput
	submitTo(t, bus, q, "cmd-a1", "conv-a")
	submitTo(t, bus, q, "cmd-a2", "conv-a")
	kept := submitTo(t, bus, q, "cmd-b1", "conv-b")
	if _, err := bus.ClaimKey(ctx, q, "conv-a", "pod"); err != nil { // the consumer of conv-a now exists
		t.Fatalf("ClaimKey: %v", err)
	}
	if err := bus.Purge(ctx, q, "conv-a"); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	convoys, err := bus.convoys.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, cv := range convoys {
		if cv.Key == "conv-a" {
			t.Fatalf("the purged key's convoy queue is still registered: %+v", cv)
		}
	}
	s, err := bus.js.Stream(ctx, bus.stream)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	info, err := s.Info(ctx, jetstream.WithSubjectFilter(bus.subj.prefix+".q.>"))
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if len(info.State.Subjects) != 1 {
		t.Fatalf("the stream holds messages on %v after the purge, want only conv-b's subject", info.State.Subjects)
	}
	claimed, err := bus.ClaimKey(ctx, q, "conv-b", "pod")
	if err != nil || claimed.UID != kept.UID {
		t.Fatalf("ClaimKey of the other key = %+v, %v, want %s", claimed, err, kept.UID)
	}
}
