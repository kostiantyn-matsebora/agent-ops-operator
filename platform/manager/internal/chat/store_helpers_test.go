package chat

import (
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"context"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandbusmemory "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
)

// testBus is a fresh, unshared in-memory command bus (async-command-bus
// task 6) — OpQueue is bus-backed now, so every fixture in this package
// that used to build a bare &OpQueue{} needs one, exactly as cmd/manager
// wires a real backend in. Unshared: two tests sharing one Backing would
// leak dedup/backoff state between them.
func testBus() command.Transport { return commandbusmemory.Open() }

// newTestStore is the unit tier's Conversations collection: the kube backend
// over the test's fake client, so a test that seeds Conversations into the
// fake and reads them back through it is exercising the same mapping the
// manager runs.
func newTestStore(c client.WithWatch) state.Collection[state.ConversationRecord] {
	coll, err := kube.Open(c, testNS, kube.ConversationLayout())
	if err != nil {
		panic(err)
	}
	return coll
}

// newTestRuns is the unit tier's Runs collection, over the same fake client.
func newTestRuns(c client.WithWatch) state.Appended[state.ConversationRecord, state.Run] {
	runs, err := kube.OpenAppended(c, testNS, kube.RunsLayout())
	if err != nil {
		panic(err)
	}
	return runs
}

// newTestBlobs is the unit tier's Blobs collection, over the same fake client.
func newTestBlobs(c client.WithWatch) state.Blobs { return kube.OpenBlobs(c, testNS) }

// recOf reads the record a test seeded under name, failing the test when the
// store does not hold it.
func recOf(t *testing.T, s state.Collection[state.ConversationRecord], name string) *state.ConversationRecord {
	t.Helper()
	rec, _, err := s.Get(t.Context(), state.Key(name))
	if err != nil {
		t.Fatalf("read record %q: %v", name, err)
	}
	return &rec
}

// testRec is a record with no client behind it, for the tests that only hand
// one to the op queue's id derivation.
func testRec(name string) *state.ConversationRecord {
	return &state.ConversationRecord{Name: name, ID: "uid-" + name, Title: "t: " + name}
}

// crRec is the record view of a Conversation CR a test built in memory, for
// the tests that hand one straight to the op queue or the router without a
// client behind it. It carries what those callers read: identity, title,
// provenance of the correlation id, phase, the bound channels and threads.
func crRec(c *agentopsv1alpha1.Conversation) *state.ConversationRecord {
	if c == nil {
		return nil
	}
	rec := &state.ConversationRecord{
		Name: c.Name, ID: string(c.UID), Title: c.Spec.Title, CorrelationID: c.Spec.CorrelationID,
		Phase: string(c.Status.Phase), Reopens: c.Status.Reopens,
	}
	if c.Spec.Signal != nil {
		rec.Signal = &state.SignalProvenance{Labels: c.Spec.Signal.Labels}
	}
	for _, ref := range c.Spec.ChannelRefs {
		rec.ChannelRefs = append(rec.ChannelRefs, ref.Name)
	}
	for _, in := range c.Spec.Inputs {
		item := state.InputItem{ID: in.ID, Type: string(in.Type), Payload: in.Payload, ReceivedAt: in.ReceivedAt.Time}
		if in.PayloadRef != nil {
			item.PayloadRef = state.Key(in.PayloadRef.Name)
		}
		if o := in.Origin; o != nil {
			item.Origin = &state.InputOrigin{Kind: string(o.Kind), Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender}
		}
		rec.Inputs = append(rec.Inputs, item)
	}
	for _, th := range c.Status.Threads {
		rec.Threads = append(rec.Threads, state.ThreadBinding{Channel: th.Channel, ThreadID: th.ThreadID})
	}
	return rec
}

func testChannel(name, typ string) *agentopsv1alpha1.Channel {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name = name
	ch.Spec.Adapter = typ
	return ch
}

// claim is what an adapter does in two calls, for the tests that only care
// about the message it ends up holding: read the oldest message, then
// acknowledge it. Nil when nothing is offered.
func claim(q *channelshandler.OpQueue, adapter string) *channelshandler.Op {
	ctx := context.Background()
	for _, op := range q.Read(ctx, adapter, 1) {
		if _, err := q.Acknowledge(ctx, adapter, op.ID); err == nil {
			return op
		}
	}
	return nil
}
