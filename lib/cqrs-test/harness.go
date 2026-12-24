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
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
)

// Queue is the harness's own declared lane, isolated from the manager's.
const Queue command.Queue = "test"

// CommandHarness is a command processor wired over an in-memory transport
// bound to the harness lane.
type CommandHarness struct {
	T         *testing.T
	Processor *command.Processor
	Transport command.Transport
}

// NewCommandHarness builds a wired command processor. The middleware chain
// is the caller's; the transport is a fresh in-memory store bound to the lane.
func NewCommandHarness(t *testing.T, mw ...cqrs.Middleware) *CommandHarness {
	t.Helper()
	tr := memory.Open(memory.WithInventory([]command.Declaration{{
		Queue:  Queue,
		Kind:   command.KindDefault,
		Policy: command.Policy{Attempts: 1, DedupWindow: time.Minute},
	}}))
	bound := command.Bind(tr, Queue)
	return &CommandHarness{T: t, Processor: command.NewProcessor(bound, mw...), Transport: bound}
}

// Register registers a pure handler. The command type is the routing key.
func Register[C, R any](h *CommandHarness, fn func(C) (R, error)) {
	h.T.Helper()
	if err := command.Register[C, R](h.Processor, fn); err != nil {
		h.T.Fatalf("register: %v", err)
	}
}

// Route wires the ordering key for a command type (infra).
func Route[C any](h *CommandHarness, key func(C) string) {
	h.T.Helper()
	if err := command.Route[C](h.Processor, key); err != nil {
		h.T.Fatalf("route: %v", err)
	}
}

// Run is the magic method: it runs the registered handler on the payload and
// returns the typed result. Mode-agnostic — a handler test reads the same
// whether production runs it sync or async.
func Run[C, R any](h *CommandHarness, cmd C) (R, error) {
	return command.Send[C, R](h.Processor, cmd)
}

// Post submits a command to the async transport. It is for the framework's
// own async tests, not for a handler test (which uses Run).
func Post[C any](h *CommandHarness, cmd C) (command.Execution, error) {
	return command.Post[C](h.Processor, cmd)
}
