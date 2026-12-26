package handler

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	commandbusmemory "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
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
	for _, th := range c.Status.Threads {
		rec.Threads = append(rec.Threads, state.ThreadBinding{Channel: th.Channel, ThreadID: th.ThreadID})
	}
	return rec
}

// crInputs is the input list of a Conversation CR a test built in memory, as the
// inputs its queue holds.
func crInputs(c *agentopsv1alpha1.Conversation) []state.InputItem {
	declared := c.Spec.Inputs //nolint:staticcheck // a fixture CR still declares its inputs in the deprecated spec field
	items := make([]state.InputItem, 0, len(declared))
	for _, in := range declared {
		item := state.InputItem{ID: in.ID, Type: string(in.Type), Payload: in.Payload, ReceivedAt: in.ReceivedAt.Time}
		if in.PayloadRef != nil {
			item.PayloadRef = state.Key(in.PayloadRef.Name)
		}
		if o := in.Origin; o != nil {
			item.Origin = &state.InputOrigin{Kind: string(o.Kind), Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender}
		}
		items = append(items, item)
	}
	return items
}

// newTestInputs is a fresh input queue over an unshared in-memory bus.
func newTestInputs() *inputqueue.Queue { return &inputqueue.Queue{Bus: commandbusmemory.Open()} }

// seedInputs queues items on the conversation, as every origination does.
func seedInputs(t *testing.T, env Env, conv *state.ConversationRecord, items ...state.InputItem) {
	t.Helper()
	for i := range items {
		if err := env.Inputs.Submit(t.Context(), conv.Name, items[i].ID, items[i], nil); err != nil {
			t.Fatalf("queue input %q: %v", items[i].ID, err)
		}
	}
}

// envWithInputs is the fan-out Env for a conversation CR a test built in memory,
// with its inputs queued.
func envWithInputs(t *testing.T, c client.WithWatch, conv *agentopsv1alpha1.Conversation) Env {
	t.Helper()
	env := Env{Reader: c, Blobs: newTestBlobs(c), Namespace: testNS, Inputs: newTestInputs()}
	seedInputs(t, env, crRec(conv), crInputs(conv)...)
	return env
}

const testNS = "agent-ops"

func closeTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := agentopsv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func nsChannel(name, adapter string) *agentopsv1alpha1.Channel {
	ch := testChannel(name, adapter)
	ch.Namespace = testNS
	return ch
}

func drain(q *OpQueue, adapter string) []*Op {
	var out []*Op
	for {
		op := q.Claim(adapter)
		if op == nil {
			return out
		}
		out = append(out, op)
	}
}

// drainCompleting is drain, but Completes each op (an empty, successful
// OpResult) before claiming the next — a well-behaved adapter's own loop,
// needed by a test that enqueues more than one op sharing a Key
// (conversation × channel): design D-2 serializes those strictly, so the
// second is not claimable until the first settles. Plain drain stays the
// default because several tests depend on the opposite — observing state
// AFTER a claim but BEFORE any completion (e.g. an undelivered-reply note
// that must survive re-derivation, not just re-queueing).
func drainCompleting(q *OpQueue, adapter string) []*Op {
	var out []*Op
	for {
		op := q.Claim(adapter)
		if op == nil {
			return out
		}
		out = append(out, op)
		q.Complete(context.Background(), op.ID, domain.OpResult{})
	}
}

// opBody is the message body an op would render from, or "" when the op carries
// no message. Tests assert on MEANING now — the markup is the adapter's.
func opBody(op *Op) string {
	if op == nil || op.Message == nil {
		return ""
	}
	return op.Message.Body
}
