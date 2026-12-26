package kube

import (
	"context"
	"sync"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// Backend is the kube backend as the manager wires it: the closed inventory,
// with every field opened over the same client and namespace, and the expiry
// sweeps the expiring collections need running beside the manager.
type Backend struct {
	// Stores is the inventory, every field implemented by this backend.
	Stores state.Stores

	sweeps []interface{ Run(context.Context) }
}

// OpenStores opens every field of state.Stores, scoped to the namespace pair
// (split-conversation-namespace): Conversations, Runs and Blobs open in
// ns.Conversations — conversation-scoped state, under the placement rule.
// AdapterState and Icons open in ns.Control, beside every other control-plane
// kind (the signals module opens its own collections there the same way) — an icon's reference is declared on
// a control-namespace object (entity-icons design D-11). The sweeps are not
// started: Run does that, once the caller has somewhere to run them.
//
// A single-namespace caller passes a pair of two equal strings, which is
// exactly today's behaviour: every field opens in the one namespace it
// always did.
func OpenStores(c client.WithWatch, ns kernel.Namespaces, opts ...Option) (*Backend, error) {
	conversations, err := Open(c, ns.Conversations, ConversationLayout(), opts...)
	if err != nil {
		return nil, err
	}
	runs, err := OpenAppended(c, ns.Conversations, RunsLayout(), opts...)
	if err != nil {
		return nil, err
	}
	adapterState, err := OpenAdapterState(c, ns.Control, opts...)
	if err != nil {
		return nil, err
	}
	return &Backend{
		Stores: state.Stores{
			Conversations: conversations,
			Runs:          runs,
			AdapterState:  adapterState,
			Blobs:         OpenBlobs(c, ns.Conversations, opts...),
			Icons:         OpenIconLibrary(c, ns.Control, opts...),
		},
	}, nil
}

// Run runs every expiry sweep until ctx is done.
func (b *Backend) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, s := range b.sweeps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Run(ctx)
		}()
	}
	wg.Wait()
}
