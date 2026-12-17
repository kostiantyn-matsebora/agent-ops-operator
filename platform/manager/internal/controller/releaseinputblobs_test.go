package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus/memory"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state/kube"
)

// busOnly hides every optional capability interface (KeyClaimer, KeyLister,
// Renewer) a wrapped commandbus.Bus might satisfy: embedding the INTERFACE
// type, not the concrete *memory handle, so the promoted method set is
// exactly commandbus.Bus's own. A test asserting the documented fallback
// needs a bus that genuinely fails the commandbus.KeyLister type assertion.
type busOnly struct{ commandbus.Bus }

// stackTwoQueuedInputs submits two inputs of conv onto the in.conversation
// queue, neither claimed, so both are live and QUEUED: the head (i1) is
// what Peek (and so convinput.Waiting) can see, and the one stacked behind
// it (i2) is exactly what Peek's own contract hides until the head settles.
func stackTwoQueuedInputs(t *testing.T, bus commandbus.Bus, conv string) {
	t.Helper()
	ctx := context.Background()
	if _, err := convinput.Submit(ctx, bus, conv, "cmd-i1", state.InputItem{ID: "i1", PayloadRef: "blob-1"}); err != nil {
		t.Fatalf("submit i1: %v", err)
	}
	if _, err := convinput.Submit(ctx, bus, conv, "cmd-i2", state.InputItem{ID: "i2", PayloadRef: "blob-2"}); err != nil {
		t.Fatalf("submit i2: %v", err)
	}
}

func mustPutBlob(t *testing.T, blobs state.Blobs, key state.Key) {
	t.Helper()
	if err := blobs.Put(context.Background(), key, state.Blob{ConversationName: "conv-1", Payload: "p"}); err != nil {
		t.Fatalf("put blob %s: %v", key, err)
	}
}

func blobExists(t *testing.T, blobs state.Blobs, key state.Key) bool {
	t.Helper()
	_, err := blobs.Get(context.Background(), key)
	switch {
	case err == nil:
		return true
	case errors.Is(err, state.ErrNotFound):
		return false
	default:
		t.Fatalf("get blob %s: %v", key, err)
		return false
	}
}

// TestReleaseInputBlobsReleasesEveryQueuedBlobBehindAnUnsettledHead is the
// fix for the blob leak found reviewing conversation-inputs-on-convoy-queues
// (design D10): releaseInputBlobs used to read only convinput.Waiting's
// head-of-key view, so a second input's blob — queued behind a first one
// Purge was about to discard right after — was never deleted and leaked
// forever once the conversation itself was gone. convinput.All, backed by
// commandbus.KeyLister, must see and release both.
func TestReleaseInputBlobsReleasesEveryQueuedBlobBehindAnUnsettledHead(t *testing.T) {
	c := fakeClaimClient(t, claimTestConv("conv-1")).Build()
	blobs := kube.OpenBlobs(c, claimTestNS)
	mustPutBlob(t, blobs, "blob-1")
	mustPutBlob(t, blobs, "blob-2")

	bus := memory.Open()
	stackTwoQueuedInputs(t, bus, "conv-1")

	r := &ConversationReconciler{Blobs: blobs, Bus: bus}
	conv := claimRec(t, claimStore(c), "conv-1")
	if err := r.releaseInputBlobs(context.Background(), conv); err != nil {
		t.Fatalf("releaseInputBlobs: %v", err)
	}

	if blobExists(t, blobs, "blob-1") {
		t.Fatal("the head input's blob survived releaseInputBlobs")
	}
	if blobExists(t, blobs, "blob-2") {
		t.Fatal("the blob stacked behind the unsettled head survived releaseInputBlobs — the leak this test guards against")
	}
}

// TestReleaseInputBlobsFallsBackToTheHeadOnlyViewWithoutKeyLister pins
// convinput.All's documented fallback: a bus with no KeyLister to offer
// keeps today's head-only behavior rather than erroring, so this gap is
// the same, known one on a backend that never implements the capability —
// not a silent new failure mode this change introduced.
func TestReleaseInputBlobsFallsBackToTheHeadOnlyViewWithoutKeyLister(t *testing.T) {
	c := fakeClaimClient(t, claimTestConv("conv-1")).Build()
	blobs := kube.OpenBlobs(c, claimTestNS)
	mustPutBlob(t, blobs, "blob-1")
	mustPutBlob(t, blobs, "blob-2")

	bus := memory.Open()
	stackTwoQueuedInputs(t, bus, "conv-1")

	r := &ConversationReconciler{Blobs: blobs, Bus: busOnly{bus}}
	conv := claimRec(t, claimStore(c), "conv-1")
	if err := r.releaseInputBlobs(context.Background(), conv); err != nil {
		t.Fatalf("releaseInputBlobs: %v", err)
	}

	if blobExists(t, blobs, "blob-1") {
		t.Fatal("the head input's blob survived releaseInputBlobs")
	}
	if !blobExists(t, blobs, "blob-2") {
		t.Fatal("the blob stacked behind the unsettled head was released without a KeyLister — the fallback no longer matches its own doc comment")
	}
}

// failingPeekAndListBus fails both Peek and ListKey, so convinput.All's own
// read (through Waiting's fallback or KeyLister) always errors — standing
// in for a bus outage while releasing a deleted conversation's blobs.
type failingPeekAndListBus struct{ commandbus.Bus }

var errReleaseInputBlobsBusBoom = errors.New("bus outage")

func (failingPeekAndListBus) Peek(context.Context, commandbus.Queue, int) ([]commandbus.Task, error) {
	return nil, errReleaseInputBlobsBusBoom
}

func (failingPeekAndListBus) ListKey(context.Context, commandbus.Queue, commandbus.Key) ([]commandbus.Task, error) {
	return nil, errReleaseInputBlobsBusBoom
}

// TestReleaseInputBlobsPropagatesAQueueReadFailure: a bus outage while
// reading what is still queued must stop the pass rather than be read as
// "nothing waiting" — leaving those blobs un-released and then leaked once
// Purge discards the key right after, in the same finalizer pass.
func TestReleaseInputBlobsPropagatesAQueueReadFailure(t *testing.T) {
	c := fakeClaimClient(t, claimTestConv("conv-1")).Build()
	r := &ConversationReconciler{Blobs: kube.OpenBlobs(c, claimTestNS), Bus: failingPeekAndListBus{memory.Open()}}
	conv := claimRec(t, claimStore(c), "conv-1")

	err := r.releaseInputBlobs(context.Background(), conv)
	if err == nil {
		t.Fatal("want the queue read failure to propagate")
	}
	if !strings.Contains(err.Error(), "read queued inputs") {
		t.Fatalf("err = %v, want it naming the queued-inputs read", err)
	}
}

// failingDeleteBlobs fails every Delete, forwarding Put/Get to the real
// state.Blobs it wraps.
type failingDeleteBlobs struct{ state.Blobs }

var errReleaseInputBlobsDeleteBoom = errors.New("delete boom")

func (failingDeleteBlobs) Delete(context.Context, state.Key) error {
	return errReleaseInputBlobsDeleteBoom
}

// TestReleaseInputBlobsPropagatesADeleteFailureOnAQueuedBlob covers the
// queued-input loop's own Delete failure (as opposed to the legacy-record
// loop just above it): a blob store outage must stop the pass, naming the
// input and the conversation it belongs to.
func TestReleaseInputBlobsPropagatesADeleteFailureOnAQueuedBlob(t *testing.T) {
	c := fakeClaimClient(t, claimTestConv("conv-1")).Build()
	bus := memory.Open()
	if _, err := convinput.Submit(context.Background(), bus, "conv-1", "cmd-i1", state.InputItem{ID: "i1", PayloadRef: "blob-1"}); err != nil {
		t.Fatalf("submit i1: %v", err)
	}
	r := &ConversationReconciler{Blobs: failingDeleteBlobs{kube.OpenBlobs(c, claimTestNS)}, Bus: bus}
	conv := claimRec(t, claimStore(c), "conv-1")

	err := r.releaseInputBlobs(context.Background(), conv)
	if err == nil {
		t.Fatal("want the blob delete failure to propagate")
	}
	if !strings.Contains(err.Error(), "release the queued blob") {
		t.Fatalf("err = %v, want it naming the queued-blob release", err)
	}
}
