package nats

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// iconLibrary is this backend's state.IconLibrary, over an Object Store —
// same reasoning as blobs.go: an icon's bytes can run to the fetch's own
// 256 KiB cap, well past a KV value's comfortable size (entity-icons design
// D-11).
type iconLibrary struct {
	store jetstream.ObjectStore
}

// newIconLibrary wires the IconLibrary capability over an already-
// bootstrapped store.
func newIconLibrary(store jetstream.ObjectStore) *iconLibrary {
	return &iconLibrary{store: store}
}

// Put stores icon under ref, replacing any value already there (an Object
// Store's own Put already does exactly this) — ten objects naming the same
// ref all land on the one wire key wireKey derives from it.
func (l *iconLibrary) Put(ctx context.Context, ref state.Key, icon state.Icon) error {
	data, err := json.Marshal(icon)
	if err != nil {
		return fmt.Errorf("nats: encode icon %q: %w", ref, err)
	}
	if _, err := l.store.PutBytes(ctx, wireKey(string(ref)), data); err != nil {
		return fmt.Errorf("nats: put icon %q: %w", ref, err)
	}
	return nil
}

// Get returns the icon stored under ref, or ErrNotFound.
func (l *iconLibrary) Get(ctx context.Context, ref state.Key) (state.Icon, error) {
	data, err := l.store.GetBytes(ctx, wireKey(string(ref)))
	if err != nil {
		if errors.Is(err, jetstream.ErrObjectNotFound) || errors.Is(err, jetstream.ErrObjectAlreadyExists) {
			return state.Icon{}, state.ErrNotFound
		}
		return state.Icon{}, fmt.Errorf("nats: get icon %q: %w", ref, err)
	}
	var icon state.Icon
	if err := json.Unmarshal(data, &icon); err != nil {
		return state.Icon{}, fmt.Errorf("nats: decode icon %q: %w", ref, err)
	}
	return icon, nil
}

var _ state.IconLibrary = (*iconLibrary)(nil)
