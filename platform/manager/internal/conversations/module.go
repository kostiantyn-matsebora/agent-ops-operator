// Package conversations is the module that owns the Conversation kind and what
// happens to one (manager-modulith design D3): the conversation reconciler with
// its admission gate, slots and the two runtime pools; the work a runtime pod
// claims and reports (GET /work, POST /work/done, POST /work/context); the
// conversation verbs (close, exit, reopen, delete, reset-context); the origination
// of a conversation from a signal or a chat command, the members a Coordinator
// opens; and the sweeps that repair what a restart leaves behind — the orphan
// sweep and the input migration.
//
// It composes itself — Entry registers its handlers and returns its triggers —
// and another module reaches it through contract/ alone. The conversation record
// itself is the foundation's shared storage schema (the AdapterState pattern):
// channels writes its thread marks, coordination reads its tree and runtimes
// reads it to build a pod, so the module is handed the foundation's handles
// rather than owning the collection.
package conversations

import (
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/domain/storagebreaker"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/trigger"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/module"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/tracehub"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// Name is the module's name, the one a caller addresses it by.
const Name kernel.ModuleName = "conversations"

// The pieces of the module the composition root and the tests build or read,
// re-exported so they import this package and nothing beneath it.
type (
	// Router is the conversation lifecycle and origination service.
	Router = handler.Router
	// Reconciler is the conversation reconciler's handler.
	Reconciler = handler.ConversationReconciler
	// Work serves the runtime pod's side of a conversation and runs the verbs.
	Work = handler.Work
	// Breaker is the install-wide judgement about context storage.
	Breaker = storagebreaker.Breaker
)

// NewStorageBreaker builds the one storage breaker both edges feed: the work
// reports and the reconciler's provisioning failures.
func NewStorageBreaker() *Breaker { return storagebreaker.New() }

// Deps is what the module needs from the composition. The conversation, run and
// blob handles are the foundation's.
type Deps struct {
	// Client reads and writes the cluster objects the reconciler owns (the
	// runtime pod, its ConfigMap); Reader reads uncached, as production's API
	// reader does.
	Client client.Client
	Reader client.Reader
	Scheme *runtime.Scheme
	// Namespaces places the wiring reads (control) and every pod (conversations).
	Namespaces kernel.Namespaces

	Conversations state.Collection[state.ConversationRecord]
	Runs          state.Appended[state.ConversationRecord, state.Run]
	Blobs         state.Blobs
	// Inputs is the conversations' input queue.
	Inputs *inputqueue.Queue
	// Activity records the hops; nil is inert.
	Activity *activity.Log
	// Chat turns on the delivery of a conversation's thread to its channels,
	// through the channels module's contract. Off, nothing is enqueued.
	Chat bool
	// Recorder emits the events a pod that cannot start reports. Nil disables
	// them.
	Recorder record.EventRecorder
	// Trace is the live trace fan-out POST /work/trace forwards an accepted
	// event to (runtime-trace design D3). Nil disables forwarding; every
	// posted batch is still accepted and answered, just with nowhere to go.
	Trace *tracehub.Hub
	// StorageBreaker is the one breaker both edges feed. Nil builds one.
	StorageBreaker *storagebreaker.Breaker
	// MasterToken derives the token a Coordinator's conversation presents.
	MasterToken string

	// MaxActiveConversations and MaxActiveMembers are the two independent pools'
	// runtime-slot ceilings; MaxQueued bounds the Pending backlog.
	MaxActiveConversations int
	MaxActiveMembers       int
	MaxQueued              int
	// NoOwnerReference is set where a conversation is not a Kubernetes object
	// (the nats backend), and turns the orphan sweep on.
	NoOwnerReference bool
	// LegacyConfigMapNamespaces are where an earlier release built MCP
	// ConfigMaps that the orphan sweep must still look at.
	LegacyConfigMapNamespaces []string
	// RuntimeStartDeadline bounds how long a pod may sit without reaching
	// Running; zero is the runtimes default.
	RuntimeStartDeadline time.Duration
	// AutoClose and AutoDelete are the two independent retention timers.
	AutoCloseEnabled    bool
	AutoCloseIdleAge    time.Duration
	AutoDeleteEnabled   bool
	AutoDeleteClosedAge time.Duration
}

func (d Deps) validate() error {
	var missing []string
	if d.Client == nil {
		missing = append(missing, "Client")
	}
	if d.Reader == nil {
		missing = append(missing, "Reader")
	}
	if d.Conversations == nil || d.Runs == nil || d.Blobs == nil {
		missing = append(missing, "Conversations, Runs and Blobs")
	}
	if d.Inputs == nil {
		missing = append(missing, "Inputs")
	}
	if len(missing) > 0 {
		return fmt.Errorf("module %q: missing dependencies: %v", Name, missing)
	}
	return nil
}

// Services are the handlers the module built, handed back for the composition
// that wires a surface over them (the HTTP edge, a test harness).
type Services struct {
	Router     *handler.Router
	Reconciler *handler.ConversationReconciler
	Work       *handler.Work
}

// Entry is the module's composition function: it registers the handlers on env
// and returns the triggers the caller attaches to the controller manager.
func Entry(d Deps) module.Entry {
	entry, _ := EntryWithServices(d)
	return entry
}

// EntryWithServices is Entry that also hands back the services it builds.
func EntryWithServices(d Deps) (module.Entry, func() Services) {
	var built Services
	entry := func(env module.Env) ([]module.Trigger, error) {
		if err := d.validate(); err != nil {
			return nil, err
		}
		s := build(d, env)
		built = s
		if err := register(env, d, s); err != nil {
			return nil, err
		}
		return triggers(env, d, s), nil
	}
	return entry, func() Services { return built }
}

func build(d Deps, env module.Env) Services {
	breaker := d.StorageBreaker
	if breaker == nil {
		breaker = storagebreaker.New()
	}
	peers := handler.Peers{Commands: env.Commands, Queries: env.Queries}
	var ops *handler.Outbox
	if d.Chat {
		ops = handler.NewOutbox(peers)
	}
	router := &handler.Router{
		Client: d.Client, Reader: d.Reader, Conversations: d.Conversations, Runs: d.Runs, Blobs: d.Blobs,
		Inputs: d.Inputs, Namespaces: d.Namespaces, Ops: ops, Activity: d.Activity, Peers: peers,
	}
	reconciler := &handler.ConversationReconciler{
		Client: d.Client, Scheme: d.Scheme,
		Conversations: d.Conversations, Runs: d.Runs, Blobs: d.Blobs, Inputs: d.Inputs, Namespaces: d.Namespaces,
		NoOwnerReference:       d.NoOwnerReference,
		MaxActiveConversations: d.MaxActiveConversations, MaxActiveMembers: d.MaxActiveMembers,
		Ops: ops, RuntimeStartDeadline: d.RuntimeStartDeadline, MasterToken: d.MasterToken,
		StorageBreaker: breaker, Activity: d.Activity, Recorder: d.Recorder,
		Router: router, Commands: env.Commands, Peers: peers,
		AutoCloseEnabled: d.AutoCloseEnabled, AutoCloseIdleAge: d.AutoCloseIdleAge,
		AutoDeleteEnabled: d.AutoDeleteEnabled, AutoDeleteClosedAge: d.AutoDeleteClosedAge,
	}
	work := &handler.Work{
		Client: d.Client, Reader: d.Reader, Conversations: d.Conversations, Runs: d.Runs, Blobs: d.Blobs,
		Inputs: d.Inputs, Namespaces: d.Namespaces, Activity: d.Activity, Router: router,
		StorageBreaker: breaker, Commands: env.Commands, Queries: env.Queries, Ops: ops, Trace: d.Trace,
	}
	return Services{Router: router, Reconciler: reconciler, Work: work}
}

func register(env module.Env, d Deps, s Services) error {
	originator := &handler.Originator{Deps: handler.Deps{
		Conversations: d.Conversations, Runs: d.Runs, Blobs: d.Blobs, Inputs: d.Inputs, Reader: d.Reader,
		Namespace: d.Namespaces.Control, Activity: d.Activity, Peers: handler.Peers{Commands: env.Commands, Queries: env.Queries}, MaxQueued: d.MaxQueued,
	}}
	s.Reconciler.RegisterCommands()
	if err := errors.Join(
		s.Work.RegisterVerbs(env.Commands),
		command.RegisterWithContext(env.Commands, s.Work.ClaimWork),
		command.Register(env.Commands, s.Work.FinishWork),
		command.RegisterWithContext(env.Commands, s.Work.PostTrace),
		command.Register(env.Commands, s.Work.RecordContextReport),
		command.RegisterWithContext(env.Commands, originator.Originate),
		query.Register(env.Queries, originator.Backlog),
		command.RegisterWithContext(env.Commands, s.Router.DeliverReply),
		command.RegisterWithContext(env.Commands, s.Router.CreateMember),
		command.RegisterWithContext(env.Commands, s.Router.CloseNamed),
		command.RegisterWithContext(env.Commands, s.Router.AppendMemberInput),
		command.RegisterWithContext(env.Commands, s.Router.Answer),
	); err != nil {
		return fmt.Errorf("module %q: register handlers: %w", Name, err)
	}
	return registerSweeps(env, d)
}

// registerSweeps registers the two sweeps' handlers. The orphan sweep stands in
// for the garbage collector where a conversation has no Kubernetes object.
func registerSweeps(env module.Env, d Deps) error {
	migration := &handler.InputMigrationSweeper{
		Conversations: d.Conversations, Inputs: d.Inputs, Blobs: d.Blobs, Commands: env.Commands,
	}
	migration.RegisterCommands()
	if d.NoOwnerReference {
		orphans := &handler.OrphanSweeper{
			Client: d.Client, Conversations: d.Conversations, Namespace: d.Namespaces.Conversations,
			LegacyConfigMapNamespaces: d.LegacyConfigMapNamespaces, Commands: env.Commands,
		}
		orphans.RegisterCommands()
	}
	return nil
}

func triggers(env module.Env, d Deps, s Services) []module.Trigger {
	out := []module.Trigger{
		&trigger.Conversation{
			Commands: env.Commands, Conversations: d.Conversations, Namespace: d.Namespaces.Conversations,
			Concurrency: s.Reconciler.ConcurrencyOrDefault(), MapPendingOnPodDelete: s.Reconciler.MapRuntimePodToPending,
		},
		&trigger.InputMigration{Commands: env.Commands},
	}
	if d.NoOwnerReference {
		out = append(out, &trigger.OrphanSweep{Commands: env.Commands})
	}
	if env.Bus != nil {
		out = append(out, &trigger.ConvQueue{Transport: env.Bus, Commands: env.Commands})
	}
	return out
}

// The contract types the composition and its tests name, re-exported.
type (
	// Originate is the command that opens or reuses a conversation for a signal.
	Originate = contract.Originate
)
