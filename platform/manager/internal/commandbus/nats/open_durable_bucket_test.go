package nats

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// TestOpenPropagatesADurableBucketOpenFailure covers Open's own error wrap
// around the second of its two task buckets (design
// conversation-inputs-on-convoy-queues, the durable "cbtasks_durable"
// bucket beside "cbtasks"): a failure opening it must fail Open itself,
// never be silently skipped because the first bucket already succeeded. A
// raw stream pre-created under the durable bucket's own derived KV stream
// name, with a configuration no valid KV store has, is what makes opening
// it as a KV fail with something other than "bucket not found" — the one
// condition the real openBucket does not know how to create through.
func TestOpenPropagatesADurableBucketOpenFailure(t *testing.T) {
	scope := newScope(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	durableStream := "KV_" + bucketName(scope, "cbtasks_durable")
	if _, err := testConn.js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     durableStream,
		Subjects: []string{durableStream + ".not-a-kv-subject"},
	}); err != nil {
		t.Fatalf("pre-create a conflicting stream: %v", err)
	}
	t.Cleanup(func() {
		_ = testConn.js.DeleteStream(context.Background(), durableStream)
	})

	_, err := Open(ctx, testConn, scope, WithInventory(fastInventory()))
	if err == nil {
		t.Fatal("want Open to fail when the durable bucket cannot be opened as a KV store")
	}
}
