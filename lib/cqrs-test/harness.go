// Package cqrstest wires the processors for tests (design D15). A test
// registers a pure handler and calls one magic method, then asserts the
// result. It never builds a transport, a consumer pool or a registry by
// hand.
//
// A handler test is MODE-AGNOSTIC: the handler is pure, so Run reads the
// same whether production runs the command sync or async. The async nature,
// convoy ordering, dedup and retry are generic behaviour, tested once in the
// framework itself (the conformance suite and the processor's dispatch
// tests), never per command.
package cqrstest

import (
	"context"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

// Queue is the harness's own declared lane, isolated from the manager's.
const Queue command.Queue = "test"

// CommandHarness is a command processor wired over an in-memory transport.
type CommandHarness struct {
	T         *testing.T
	Processor *command.Processor
	Transport command.Transport
}

// NewCommandHarness builds a wired command processor. The middleware chain
// is the caller's; the transport is a fresh in-memory store.
func NewCommandHarness(t *testing.T, mw ...cqrs.Middleware) *CommandHarness {
	t.Helper()
	tr := memory.Open(memory.WithInventory([]command.Declaration{{
		Queue:  Queue,
		Kind:   command.KindDefault,
		Policy: command.Policy{Attempts: 1, DedupWindow: time.Minute},
	}}))
	return &CommandHarness{T: t, Processor: command.NewProcessor(tr, mw...), Transport: tr}
}

// Register registers a pure handler for a command kind on the harness queue.
func Register[C, R any](h *CommandHarness, kind cqrs.Kind, fn func(C) (R, error)) {
	h.T.Helper()
	if err := command.Register[C, R](h.Processor, kind, Queue, fn); err != nil {
		h.T.Fatalf("register %q: %v", kind, err)
	}
}

// Run is the magic method: it runs the registered handler on the command's
// payload and returns the typed result. Mode-agnostic — a handler test reads
// the same whether production runs it sync or async.
func Run[C, R any](h *CommandHarness, cmd cqrs.Command[C]) (R, error) {
	return command.Send[C, R](h.Processor, context.Background(), cmd)
}

// Post submits a command to the async transport. It is for the framework's
// own async tests, not for a handler test (which uses Run).
func Post[C any](h *CommandHarness, cmd cqrs.Command[C]) (command.Execution, error) {
	return command.Post[C](h.Processor, context.Background(), cmd)
}