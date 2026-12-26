package nats

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// TestIconLibraryGetReportsADecodeErrorOnCorruptStoredData pins the one
// Get-side failure the generic conformance suite (RunIconLibrary) never
// reaches — every write it makes goes through Put, which always marshals a
// valid state.Icon, so the only way to see a non-JSON value under a ref is
// to write one directly to the backing object store, bypassing Put.
func TestIconLibraryGetReportsADecodeErrorOnCorruptStoredData(t *testing.T) {
	ctx := context.Background()
	b := openBackend(t, sharedTestConn(t), newScope(t))

	ref := state.Key("mdi:corrupt")
	if _, err := b.iconsStore.PutBytes(ctx, wireKey(string(ref)), []byte("not json")); err != nil {
		t.Fatalf("PutBytes (corrupting the stored value directly): %v", err)
	}

	if _, err := b.Stores.Icons.Get(ctx, ref); err == nil {
		t.Fatal("Get: got nil error, want a decode error for the corrupt stored value")
	}
}
