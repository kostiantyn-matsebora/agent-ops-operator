package signals

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/chat"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signalroute"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/handler"
	signalstore "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/store"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/trigger"
	wiringhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/handler"
)

// inbound is the /signal/inbound door as the signals module composes it,
// stood up over a fake cluster: the accept handler behind the route's own
// decode and encode, the in.signal lane's ingest handler, and — answering what
// the module asks of the others — the wiring module's claimant queries and the
// conversation and chat code cmd/manager registers for the conversations and
// channels contracts. The tests below drive it by HTTP request and by claimed
// task, as the manager's own server and consumer pool do.
type inbound struct {
	Reader        client.Reader
	Client        client.Client
	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	Signals       state.Expiring[signalstore.SignalRecord]
	Ops           *channelshandler.OpQueue
	Router        *chat.Router
	Inputs        *inputqueue.Queue
	Activity      *activity.Log
	Transport     command.Transport
	Commands      *command.Processor
	AdapterToken  string
	lane          *command.Processor
}

const sigTestNamespace = "agent-ops"

func inboundScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

// sigServer builds the door over a fake client seeded with the given objects.
func sigServer(t *testing.T, objs ...client.Object) (*inbound, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(inboundScheme(t)).
		WithStatusSubresource(&agentopsv1alpha1.Conversation{}, &agentopsv1alpha1.Signal{}).
		WithObjects(objs...).Build()
	return newInbound(t, c), c
}

func newInbound(t *testing.T, c client.WithWatch) *inbound {
	t.Helper()
	ns := kernel.Namespaces{Control: sigTestNamespace, Conversations: sigTestNamespace}
	backend, err := kube.OpenStores(c, ns)
	if err != nil {
		t.Fatal(err)
	}
	owned, _, err := signalstore.OpenKube(c, ns)
	if err != nil {
		t.Fatal(err)
	}
	acts := activity.New(64)
	bus := memory.Open()
	inputs := &inputqueue.Queue{Bus: memory.Open(), Conversations: backend.Stores.Conversations}
	q := &channelshandler.OpQueue{Conversations: backend.Stores.Conversations, Runs: backend.Stores.Runs, Registry: channelshandler.NewRegistry(), Activity: acts, Transport: bus}
	router := &chat.Router{Client: c, Reader: c, Conversations: backend.Stores.Conversations, Runs: backend.Stores.Runs, Blobs: backend.Stores.Blobs, Inputs: inputs, Namespaces: ns, Ops: q, Activity: acts}
	in := &inbound{
		Inputs: inputs,
		Reader: c, Client: c, Conversations: backend.Stores.Conversations, Runs: backend.Stores.Runs, Blobs: backend.Stores.Blobs,
		Signals: owned.Signals, Ops: q, Router: router, Activity: acts, Transport: bus, AdapterToken: "sig-test-master",
		Commands: command.NewProcessor(nil),
	}
	queries := query.NewProcessor()
	claimants := &wiringhandler.Claimants{Reader: c, Control: sigTestNamespace}
	originator := &signalroute.Originator{Deps: signalroute.Deps{
		Conversations: in.Conversations, Runs: in.Runs, Blobs: in.Blobs, Inputs: inputs, Reader: c,
		Namespace: sigTestNamespace, Activity: acts, MaxQueued: 50,
	}}
	bridge := &chat.SignalBridge{Reader: c, Namespace: sigTestNamespace, Router: router, Ops: q}
	if regErr := errors.Join(
		query.Register(queries, claimants.ForSource),
		query.Register(queries, claimants.One),
		query.Register(queries, originator.Backlog),
		query.Register(queries, bridge.ChannelExists),
		query.Register(queries, bridge.ChatText),
		command.RegisterWithContext(in.Commands, originator.Originate),
		command.RegisterWithContext(in.Commands, bridge.Notify),
		command.RegisterWithContext(in.Commands, bridge.Answer),
		command.RegisterWithContext(in.Commands, bridge.DeliverReply),
	); regErr != nil {
		t.Fatal(regErr)
	}
	d := Deps{Client: c, Reader: c, Namespaces: ns, Collections: owned, Activity: acts}
	side, err := newIngest(d, module.Env{Commands: in.Commands, Queries: queries, Bus: bus},
		handler.Peers{Commands: in.Commands, Queries: queries})
	if err != nil {
		t.Fatal(err)
	}
	in.lane = side.lane
	if regErr := command.RegisterWithContext(in.Commands, side.accept.Handle); regErr != nil {
		t.Fatal(regErr)
	}
	return in
}

// Handler is POST /signal/inbound as the route table binds it, minus the
// token check (the HTTP edge's own).
func (in *inbound) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /signal/inbound", httptransport.Sync(in.Commands, trigger.DecodeInbound, trigger.EncodeAccepted))
	return mux
}

// IngestProcessor is the in.signal lane's processor — what the pool dispatches.
func (in *inbound) IngestProcessor() *command.Processor { return in.lane }

// The wire field names the tests post.
const (
	fieldSource       = "source"
	fieldInitiationID = "initiationId"
)

func acceptedIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var out struct {
		TaskIDs []string `json:"taskIds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.TaskIDs
}

// claimOp is what an adapter does in two calls: read the oldest message, then
// acknowledge it. Nil when nothing is offered.
func claimOp(q *channelshandler.OpQueue, adapter string) *channelshandler.Op {
	ctx := context.Background()
	for _, op := range q.Read(ctx, adapter, 1) {
		if _, err := q.Acknowledge(ctx, adapter, op.ID); err == nil {
			return op
		}
	}
	return nil
}
