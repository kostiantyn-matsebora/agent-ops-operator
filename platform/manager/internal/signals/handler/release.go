package handler

import (
	"context"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
)

const (
	releaseMaxAttempts  = 5
	releaseBackoffStart = 50 * time.Millisecond
)

// LiveSourceID reads the identity of the source that holds name right now,
// from the authoritative store of configuration and never a cache. held is
// false when no source holds the name.
type LiveSourceID func(ctx context.Context, name string) (id string, held bool, err error)

// SourceReleaser releases a deleted source's signals, cooldown window and
// receipt counters.
// It is a helper over the contract, not an operation of it: the decision
// reads the live source, which is not state-store state.
type SourceReleaser struct {
	Signals   state.Collection[store.SignalRecord]
	Cooldowns state.Collection[store.CooldownWindow]
	// Receipts is optional: nil leaves the counters alone.
	Receipts state.Collection[store.Received]
	Live     LiveSourceID
	// Backoff is the first retry delay, doubled each attempt. Zero is the default.
	Backoff time.Duration
}

// Release deletes every signal of the named source that does not belong to
// the source holding the name now, then clears the window if no source holds
// it. The caller supplies no identity: a successor created at any point
// during the release keeps its signals. Idempotent.
func (r *SourceReleaser) Release(ctx context.Context, name string) error {
	listed, err := r.Signals.List(ctx, store.SignalBySource, name)
	if err != nil {
		return fmt.Errorf("list signals of source %q: %w", name, err)
	}
	for i := range listed {
		if relErr := r.releaseSignal(ctx, name, state.Key(listed[i].Name)); relErr != nil {
			return relErr
		}
	}
	_, held, err := r.Live(ctx, name)
	if err != nil {
		return fmt.Errorf("read source %q to release it: %w", name, err)
	}
	if held {
		return nil
	}
	return r.removeWindow(ctx, name)
}

// removeWindow removes what nothing holds the name for any more. Under the kube
// backend the window and counters live on the SignalSource object and vanish
// with it; a backend that keeps them as records of their own must remove them
// here, or every source name ever used leaves two behind. Delete of a record
// that is not there is not an error.
func (r *SourceReleaser) removeWindow(ctx context.Context, name string) error {
	if err := r.Cooldowns.Delete(ctx, state.Key(name)); err != nil {
		return fmt.Errorf("remove the cooldown window of source %q: %w", name, err)
	}
	if r.Receipts == nil {
		return nil
	}
	if err := r.Receipts.Delete(ctx, state.Key(name)); err != nil {
		return fmt.Errorf("remove the receipt counters of source %q: %w", name, err)
	}
	return nil
}

// releaseSignal decides one signal on the version read last and the source
// holding the name at that moment, retrying a conflict with back-off.
func (r *SourceReleaser) releaseSignal(ctx context.Context, source string, key state.Key) error {
	delay := r.Backoff
	if delay <= 0 {
		delay = releaseBackoffStart
	}
	var lastErr error
	for attempt := 0; attempt < releaseMaxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("release wait: %w", ctx.Err())
			case <-time.After(delay):
			}
			delay *= 2
		}
		err := r.tryRelease(ctx, source, key)
		if err == nil {
			return nil
		}
		if !errors.Is(err, state.ErrConflict) {
			return fmt.Errorf("release signal %q of source %q: %w", key, source, err)
		}
		lastErr = err
	}
	return fmt.Errorf("release signal %q of source %q: exhausted %d attempts: %w", key, source, releaseMaxAttempts, lastErr)
}

// tryRelease re-reads the signal and the live source and deletes the signal
// under the revision it read, unless it was recorded under the identity of
// the source holding the name. Already gone is success.
func (r *SourceReleaser) tryRelease(ctx context.Context, source string, key state.Key) error {
	rec, rev, err := r.Signals.Get(ctx, key)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	id, held, err := r.Live(ctx, source)
	if err != nil {
		return fmt.Errorf("read source %q: %w", source, err)
	}
	if held && rec.SourceID != "" && rec.SourceID == id {
		return nil
	}
	// Conditional on the revision just decided on: a signal rewritten since
	// conflicts, and the caller re-reads and decides again.
	err = r.Signals.DeleteAt(ctx, key, rev)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	return err
}

// LiveSignalSource builds a LiveSourceID reading a SignalSource's UID
// straight from the API server — never a cache, since a release's decision
// must be against the identity holding the name NOW, the same one publication
// stamps into a fresh Signal's SourceID. A SignalSource is a configuration
// kind and stays on the Kubernetes API under every backend, so reading it
// directly here is not a door to the guarded Signal/Conversation state.
func LiveSignalSource(reader client.Reader, namespace string) LiveSourceID {
	return func(ctx context.Context, name string) (string, bool, error) {
		var src agentopsv1alpha1.SignalSource
		if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &src); err != nil {
			if apierrors.IsNotFound(err) {
				return "", false, nil
			}
			return "", false, fmt.Errorf("read the SignalSource: %w", err)
		}
		return string(src.UID), true, nil
	}
}

// releaseOrphans removes every Signal of a source that no longer exists. The
// manager does this itself rather than rely on an owner reference being
// honoured: the store may not be the Kubernetes API, and under envtest no
// garbage collector runs. The pass knows the identity its Signal recorded, so a
// successor that took the name meanwhile keeps its own signals and window.
func (h *Consumer) releaseOrphans(ctx context.Context, source string) error {
	log.FromContext(ctx).Info("releasing the signals of a source that no longer exists", "source", source)
	releaser := &SourceReleaser{
		Signals: h.Signals, Cooldowns: h.CooldownWindows, Receipts: h.Receipts,
		Live: LiveSignalSource(h.Reader, h.Namespace),
	}
	return releaser.Release(ctx, source)
}
