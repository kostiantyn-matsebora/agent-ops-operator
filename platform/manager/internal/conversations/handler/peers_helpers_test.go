package handler

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"
	wiringcontract "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/addressing"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/peers"
)

// peerWorld is what the peer modules are composed over in a unit test: the
// client, the control namespace, the op queue a test inspects, the stores a
// conversation lives in and the bootstrap runtime config.
type peerWorld struct {
	c     client.Client
	ns    string
	q     *channelshandler.OpQueue
	store state.Collection[state.ConversationRecord]
	runs  state.Appended[state.ConversationRecord, state.Run]
	rt    runtimes.Config
}

// peersOver composes the peer modules over q, the op queue a test inspects,
// and the stores a conversation lives in, and returns the Peers a handler
// reaches them through.
func peersOver(t *testing.T, w peerWorld, opts ...func(*peers.Config)) Peers {
	t.Helper()
	c, ns, q, store, runs, rt := w.c, w.ns, w.q, w.store, w.runs, w.rt
	cfg := peers.Config{
		Reader: c, Client: c, Namespaces: kernel.Namespaces{Control: ns, Conversations: ns},
		Ops: q, Conversations: store, Runs: runs, Blobs: blobsOver(c, ns), Runtime: rt,
	}
	for _, o := range opts {
		o(&cfg)
	}
	cmds, queries := peers.Wire(t, cfg)
	return Peers{Commands: cmds, Queries: queries}
}

// testWatchClient is c as the store helpers take it.
func testWatchClient(c client.Client) client.WithWatch { return c.(client.WithWatch) }

// parseAddr is the addressing rule a test applies to a typed command, in the
// shape the router takes it: the wiring module's own contract answer.
func parseAddr(text string) (wiringcontract.Addressing, bool) {
	cmd, ok := addressing.Parse(text)
	return wiringcontract.Addressing{Parsed: ok, Pipeline: cmd.Pipeline, Rest: cmd.Rest}, ok
}

// bareRouter is a Router with only its peers wired, for the pure command
// recognisers.
func bareRouter(t *testing.T) *Router {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(closeTestScheme(t)).Build()
	q := &channelshandler.OpQueue{Conversations: newTestStore(c), Runs: newTestRuns(c), Registry: channelshandler.NewRegistry(), Transport: testBus()}
	return &Router{Peers: peersOver(t, peerWorld{c: c, ns: testNS, q: q, store: newTestStore(c), runs: newTestRuns(c), rt: runtimes.Config{}})}
}

// blobsOver is the blob store over c where c can watch, and over an empty
// client of its own where c is a wrapper that cannot (the fan-out reads none
// there).
func blobsOver(c client.Client, ns string) state.Blobs {
	w, ok := c.(client.WithWatch)
	if !ok {
		w = fake.NewClientBuilder().Build()
	}
	return kube.OpenBlobs(w, ns)
}
