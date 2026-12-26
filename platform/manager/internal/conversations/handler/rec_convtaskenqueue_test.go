// async-command-bus task 5.4: closeBudgetExceeded and autoCloseConversation
// ENQUEUE a "conv" task when Transport is set, and fall back to calling
// chat.Router directly, inline, when it is not — every OTHER reconciler
// test in this package builds a ConversationReconciler with no Transport at all,
// and must keep working unchanged.
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes"

	"sigs.k8s.io/controller-runtime/pkg/client"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelshandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
	coordinationhandler "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/handler"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// routerOver builds a bare chat.Router over store (and c, for the Channel
// lookups a farewell's eachBoundThread performs — none here, since
// claimTestConv binds no channel) — enough for CloseBudgetExceeded/
// AutoCloseConversation's own farewell+patch, the inline fallback path
// these tests confirm is unchanged when Transport is nil.
func routerOver(t *testing.T, c client.Client, store state.Collection[state.ConversationRecord]) *Router {
	t.Helper()
	q := &channelshandler.OpQueue{Conversations: store, Registry: channelshandler.NewRegistry(), Transport: memory.Open()}
	p := peersOver(t, peerWorld{c: c, ns: claimTestNS, q: q, store: store, runs: claimRunsCollection(testWatchClient(c)), rt: runtimes.Config{}})
	return &Router{Client: c, Reader: c, Conversations: store, Namespaces: kernel.Namespaces{Control: claimTestNS, Conversations: claimTestNS}, Ops: NewOutbox(p), Peers: p}
}

// convProducer is the processor main plugs for the reconciler: bound to the
// "conv" lane of bus, with the close command registered (the handler is
// httpapi's, which this package cannot import, so a no-op stands in) and its
// ordering key routed.
func convProducer(t *testing.T, bus command.Transport) *command.Processor {
	t.Helper()
	p := command.NewProcessor(nil)
	command.Plug(p).Transport(bus).Lane(conversationtask.Queue).Apply()
	if err := command.Register(p, func(conversationtask.CloseCommand) (struct{}, error) { return struct{}{}, nil }); err != nil {
		t.Fatal(err)
	}
	if err := conversationtask.RegisterKeys(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAutoCloseConversationEnqueuesAConvTaskWhenBusIsSet(t *testing.T) {
	c := fakeClaimClient(t, claimTestConv("c-1")).Build()
	store := claimStore(c)
	bus := memory.Open()
	r := &ConversationReconciler{Conversations: store, Commands: convProducer(t, bus), Router: routerOver(t, c, store)}
	conv := claimRec(t, store, "c-1")

	if err := r.autoCloseConversation(context.Background(), conv, 90*time.Minute); err != nil {
		t.Fatal(err)
	}
	task, err := bus.Claim(context.Background(), conversationtask.Queue, "test")
	if err != nil {
		t.Fatal(err)
	}
	var p conversationtask.CloseCommand
	if err := json.Unmarshal(task.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if p.CloseKind != conversationtask.CloseAuto || p.Conversation != "c-1" || p.CascadeMember {
		t.Fatalf("want a close/auto command for c-1, got %+v", p)
	}
	if task.CommandID != "auto-close:c-1" || task.Key != "c-1" {
		t.Fatalf("want dedup id auto-close:c-1 and key c-1, got %q / %q", task.CommandID, task.Key)
	}
	if time.Duration(p.IdleForMS)*time.Millisecond != 90*time.Minute {
		t.Fatalf("want the idle window round-tripped, got %dms", p.IdleForMS)
	}
}

// registerCoordination answers the Escalate the reconciler sends with the
// coordination module's own handler, over the conversations bridge the
// composition root wires — the rule lives there, which this package cannot
// import in production code.
func registerCoordination(t *testing.T, p *command.Processor, c client.Client, store state.Collection[state.ConversationRecord], router *Router) {
	t.Helper()
	bridge := router
	verbs := &coordinationhandler.Verbs{Reader: c, Namespace: claimTestNS, Conversations: store, Commands: p}
	if err := errors.Join(
		command.RegisterWithContext(p, bridge.CreateMember),
		command.RegisterWithContext(p, bridge.CloseNamed),
		command.RegisterWithContext(p, bridge.AppendMemberInput),
		command.RegisterWithContext(p, verbs.Escalate),
	); err != nil {
		t.Fatal(err)
	}
}

// A budget edge ESCALATES and closes nothing: the root stays open and so does
// every live member, so the next root input can re-task them. No close task is
// submitted either, bus or no bus.
func TestEscalateBudgetExceededClosesNeitherTheRootNorItsMembers(t *testing.T) {
	root := claimTestConv("root-1")
	member := claimTestConv("member-1")
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: "root-1", Entry: "worker"}
	member.Labels = map[string]string{agentopsv1alpha1.LabelCausedBy: "root-1"}
	c := fakeClaimClient(t, root, member).Build()
	store := claimStore(c)
	bus := memory.Open()
	router := routerOver(t, c, store)
	commands := convProducer(t, bus)
	registerCoordination(t, commands, c, store, router)
	r := &ConversationReconciler{Conversations: store, Commands: commands, Router: router}
	conv := claimRec(t, store, "root-1")

	if err := r.escalateBudgetExceeded(context.Background(), conv, "digest"); err != nil {
		t.Fatal(err)
	}
	got := claimRec(t, store, "root-1")
	if got.EscalatedAt == nil || got.EscalationMessage != "digest" {
		t.Fatalf("the root must escalate with the digest, got %+v", got)
	}
	if got.Phase == state.PhaseClosed {
		t.Fatal("a budget edge must never close the root")
	}
	if m := claimRec(t, store, "member-1"); m.Phase == state.PhaseClosed {
		t.Fatal("a budget edge must never close a member")
	}
	// Claim blocks on an empty queue: an expired context is the "nothing there" answer.
	cctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if task, err := bus.Claim(cctx, conversationtask.Queue, "test"); err == nil {
		t.Fatalf("a budget edge must submit no close task, got %+v", task)
	}
}

func TestAutoCloseConversationFallsBackToTheRouterWhenBusIsNil(t *testing.T) {
	c := fakeClaimClient(t, claimTestConv("c-1")).Build()
	store := claimStore(c)
	r := &ConversationReconciler{Conversations: store, Router: routerOver(t, c, store)}
	conv := claimRec(t, store, "c-1")

	if err := r.autoCloseConversation(context.Background(), conv, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	got := claimRec(t, store, "c-1")
	if got.Phase != state.PhaseClosed {
		t.Fatalf("with no Transport, the Router must close inline, got phase %q", got.Phase)
	}
}
