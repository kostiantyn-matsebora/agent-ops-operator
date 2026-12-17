package nats

import (
	"context"
	"errors"
	"testing"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

// This file is the tester's own coverage of ClaimKey/attachKeyConsumer/
// fetchOne's and Purge's defensive error-wrap branches (design
// conversation-inputs-on-convoy-queues, D3/D5), which the happy-path
// conformance runs never reach.

// TestClaimKeyRefusesAnUnknownQueue covers ClaimKey's own decl() error
// branch: a queue the inventory never declared must be refused outright,
// never treated as though it had a policy.
func TestClaimKeyRefusesAnUnknownQueue(t *testing.T) {
	b := openBus(t, newScope(t))
	if _, err := b.ClaimKey(context.Background(), "no-such-queue", "k", "c1"); !errors.Is(err, commandbus.ErrUnknownQueue) {
		t.Fatalf("err = %v, want ErrUnknownQueue", err)
	}
}

// TestClaimKeyPropagatesAnAttachFailure covers ClaimKey's own propagation
// of attachKeyConsumer's failure (and, through it, attachKeyConsumer's own
// Ensure-failure branch): an already-canceled context must fail the whole
// call, not be retried forever.
func TestClaimKeyPropagatesAnAttachFailure(t *testing.T) {
	b := openBus(t, newScope(t))
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.ClaimKey(canceled, "conv", "key-canceled", "c1"); err == nil {
		t.Fatal("want ClaimKey to fail on an already-canceled context")
	}
}

// consumerCreateFailJS forwards every call to the real jetstream.JetStream
// but fails CreateOrUpdateConsumer outright.
type consumerCreateFailJS struct{ jetstream.JetStream }

var errConsumerCreateBoom = errors.New("create-or-update-consumer boom")

func (consumerCreateFailJS) CreateOrUpdateConsumer(context.Context, string, jetstream.ConsumerConfig) (jetstream.Consumer, error) {
	return nil, errConsumerCreateBoom
}

// TestAttachKeyConsumerPropagatesAConsumerCreateFailure covers
// attachKeyConsumer's own CreateOrUpdateConsumer error wrap, reached only
// after Ensure (the convoy queue registry entry) has already succeeded.
func TestAttachKeyConsumerPropagatesAConsumerCreateFailure(t *testing.T) {
	b := openBus(t, newScope(t))
	b.js = consumerCreateFailJS{b.js}
	decl, err := b.decl("conv", commandbus.KindDefault)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.attachKeyConsumer(context.Background(), "conv", "key-consumer-create-fail", decl); !errors.Is(err, errConsumerCreateBoom) {
		t.Fatalf("err = %v, want it wrapping the CreateOrUpdateConsumer failure", err)
	}
}

// fetchFailConsumer forwards every call to the real jetstream.Consumer but
// fails Fetch outright.
type fetchFailConsumer struct{ jetstream.Consumer }

var errFetchBoom = errors.New("fetch boom")

func (fetchFailConsumer) Fetch(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
	return nil, errFetchBoom
}

// TestFetchOnePropagatesAFetchFailure covers fetchOne's own Fetch error
// wrap, and — through ClaimKey's own loop — its propagation up to the
// caller.
func TestFetchOnePropagatesAFetchFailure(t *testing.T) {
	b := openBus(t, newScope(t))
	ctx := context.Background()
	decl, err := b.decl("conv", commandbus.KindDefault)
	if err != nil {
		t.Fatal(err)
	}
	cons, err := b.attachKeyConsumer(ctx, "conv", "key-fetch-fail", decl)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := b.fetchOne(ctx, fetchFailConsumer{cons}, "c1"); !errors.Is(err, errFetchBoom) {
		t.Fatalf("err = %v, want it wrapping the Fetch failure", err)
	}
}

// closedEmptyBatch is a MessageBatch whose Messages channel is already
// closed, reporting err from Error() — the shape a real batch takes when
// Fetch's own heartbeat/delivery fails partway, or when nothing arrived
// before FetchMaxWait and nothing went wrong either.
type closedEmptyBatch struct {
	ch  <-chan jetstream.Msg
	err error
}

func (b closedEmptyBatch) Messages() <-chan jetstream.Msg { return b.ch }
func (b closedEmptyBatch) Error() error                   { return b.err }

func newClosedEmptyBatch(err error) closedEmptyBatch {
	ch := make(chan jetstream.Msg)
	close(ch)
	return closedEmptyBatch{ch: ch, err: err}
}

type fixedBatchConsumer struct {
	jetstream.Consumer
	batch jetstream.MessageBatch
}

func (f fixedBatchConsumer) Fetch(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
	return f.batch, nil
}

// TestFetchOnePropagatesABatchError covers fetchOne's own batch.Error()
// branch: a channel that closed with no message, but an error attached to
// the batch itself, must be reported, never read as "nothing offered".
func TestFetchOnePropagatesABatchError(t *testing.T) {
	b := openBus(t, newScope(t))
	ctx := context.Background()
	decl, err := b.decl("conv", commandbus.KindDefault)
	if err != nil {
		t.Fatal(err)
	}
	cons, err := b.attachKeyConsumer(ctx, "conv", "key-fetch-batch-error", decl)
	if err != nil {
		t.Fatal(err)
	}
	batchErr := errors.New("batch boom")

	_, _, err = b.fetchOne(ctx, fixedBatchConsumer{Consumer: cons, batch: newClosedEmptyBatch(batchErr)}, "c1")
	if !errors.Is(err, batchErr) {
		t.Fatalf("err = %v, want it wrapping the batch's own error", err)
	}
}

// TestFetchOneReportsNoTaskWithNoErrorOnAnEmptyFetch covers fetchOne's own
// legitimate "nothing offered yet" branch: a channel that closed with no
// message and no batch error must come back ok=false, err=nil — the
// caller's loop tries again, it does not fail.
func TestFetchOneReportsNoTaskWithNoErrorOnAnEmptyFetch(t *testing.T) {
	b := openBus(t, newScope(t))
	ctx := context.Background()
	decl, err := b.decl("conv", commandbus.KindDefault)
	if err != nil {
		t.Fatal(err)
	}
	cons, err := b.attachKeyConsumer(ctx, "conv", "key-fetch-empty", decl)
	if err != nil {
		t.Fatal(err)
	}

	_, ok, err := b.fetchOne(ctx, fixedBatchConsumer{Consumer: cons, batch: newClosedEmptyBatch(nil)}, "c1")
	if err != nil {
		t.Fatalf("err = %v, want nil on a legitimately empty fetch", err)
	}
	if ok {
		t.Fatal("ok = true, want false: nothing was actually fetched")
	}
}

// streamLookupFailJS forwards every call to the real jetstream.JetStream
// but fails Stream outright.
type streamLookupFailJS struct{ jetstream.JetStream }

var errStreamLookupBoom = errors.New("stream lookup boom")

func (streamLookupFailJS) Stream(context.Context, string) (jetstream.Stream, error) {
	return nil, errStreamLookupBoom
}

// TestPurgePropagatesAStreamLookupFailure covers Purge's own b.js.Stream
// error wrap, the very first thing Purge does.
func TestPurgePropagatesAStreamLookupFailure(t *testing.T) {
	b := openBus(t, newScope(t))
	b.js = streamLookupFailJS{b.js}
	if err := b.Purge(context.Background(), "conv", "key-purge-stream-fail"); !errors.Is(err, errStreamLookupBoom) {
		t.Fatalf("err = %v, want it wrapping the Stream lookup failure", err)
	}
}

// purgeFailStream forwards every call to the real jetstream.Stream but
// fails Purge outright.
type purgeFailStream struct{ jetstream.Stream }

var errSubjectPurgeBoom = errors.New("subject purge boom")

func (purgeFailStream) Purge(context.Context, ...jetstream.StreamPurgeOpt) error {
	return errSubjectPurgeBoom
}

// purgeFailJS forwards Stream to the real jetstream.JetStream, wrapping its
// result so the returned Stream's own Purge fails.
type purgeFailJS struct{ jetstream.JetStream }

func (f purgeFailJS) Stream(ctx context.Context, name string) (jetstream.Stream, error) {
	s, err := f.JetStream.Stream(ctx, name)
	if err != nil {
		return nil, err
	}
	return purgeFailStream{s}, nil
}

// TestPurgePropagatesASubjectPurgeFailure covers Purge's own s.Purge error
// wrap, reached once the stream lookup itself has already succeeded.
func TestPurgePropagatesASubjectPurgeFailure(t *testing.T) {
	b := openBus(t, newScope(t))
	b.js = purgeFailJS{b.js}
	if err := b.Purge(context.Background(), "conv", "key-purge-subject-fail"); !errors.Is(err, errSubjectPurgeBoom) {
		t.Fatalf("err = %v, want it wrapping the subject purge failure", err)
	}
}
