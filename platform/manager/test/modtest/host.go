package modtest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/memory"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

// Lane is the harness's own declared command lane, isolated from the
// manager's.
const Lane command.Queue = "modtest"

// Env is what a module's entry receives: the processors it registers its
// handlers on, and the in-memory bus its async commands post to. The module's
// own collections are NOT here — the caller constructs them and closes over
// them, exactly as main hands each module only its own (design D6).
type Env struct {
	Commands *command.Processor
	Queries  *query.Processor
	Bus      command.Transport
}

// Trigger is what a module's entry returns to be run: a reconciler, a
// poller, anything with a start that returns when its context is done.
type Trigger interface {
	Start(ctx context.Context) error
}

// Entry is a module's one composition function (design D8): it registers the
// module's handlers on Env and returns the triggers to run.
type Entry func(Env) ([]Trigger, error)

// Host composes modules over one shared pair of processors and the memory
// bus, and runs their triggers until the test ends.
type Host struct {
	t   *testing.T
	env Env

	mu       sync.Mutex
	composed map[kernel.ModuleName]bool
	cancel   context.CancelFunc
	ctx      context.Context
	running  sync.WaitGroup
}

// New builds an empty Host. Its triggers are stopped, and waited for, when
// the test ends.
func New(t *testing.T, mw ...cqrs.Middleware) *Host {
	t.Helper()
	bus := command.Bind(memory.Open(memory.WithInventory([]command.Declaration{{
		Queue:  Lane,
		Kind:   command.KindDefault,
		Policy: command.Policy{Attempts: 1, DedupWindow: time.Minute},
	}})), Lane)
	ctx, cancel := context.WithCancel(context.Background())
	h := &Host{
		t: t,
		env: Env{
			Commands: command.NewProcessor(bus, mw...),
			Queries:  query.NewProcessor(mw...),
			Bus:      bus,
		},
		composed: map[kernel.ModuleName]bool{},
		ctx:      ctx,
		cancel:   cancel,
	}
	t.Cleanup(func() {
		cancel()
		h.running.Wait()
	})
	return h
}

// Compose runs a module's entry under name and starts its triggers. A name
// composed twice is a test bug and fails the test, as does an entry error.
func (h *Host) Compose(name kernel.ModuleName, entry Entry) {
	h.t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.composed[name] {
		h.t.Fatalf("modtest: module %q composed twice", name)
	}
	triggers, err := entry(h.env)
	if err != nil {
		h.t.Fatalf("modtest: compose module %q: %v", name, err)
	}
	h.composed[name] = true
	for _, tr := range triggers {
		h.running.Add(1)
		go func() {
			defer h.running.Done()
			if err := tr.Start(h.ctx); err != nil && h.ctx.Err() == nil {
				h.t.Errorf("modtest: module %q trigger stopped: %v", name, err)
			}
		}()
	}
}

// Env is the processors and bus the harness composes modules over, for a
// test that registers a collaborator by hand.
func (h *Host) Env() Env { return h.env }

func (h *Host) isComposed(name kernel.ModuleName) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.composed[name]
}

// Send runs a command a module owns, in process. A module that is not
// composed is refused with kernel.Absent; a command type nothing registered
// is refused by the processor, `not_found`.
func Send[C, R any](h *Host, module kernel.ModuleName, cmd C) (R, error) {
	var zero R
	if !h.isComposed(module) {
		return zero, kernel.Absent(module)
	}
	return command.Send[C, R](h.env.Commands, cmd)
}

// Ask runs a query a module owns, in process, with the same refusals as Send.
func Ask[Q, D any](h *Host, module kernel.ModuleName, q Q) (cqrs.QueryResponse[D], error) {
	if !h.isComposed(module) {
		err := kernel.Absent(module)
		return cqrs.QueryResponse[D]{Err: err}, err
	}
	return query.Execute[Q, D](h.env.Queries, q)
}

// Register registers a pure command handler on env, failing as a module's
// entry would: with the registration's own error and the module named.
func Register[C, R any](env Env, module kernel.ModuleName, fn func(C) (R, error)) error {
	if err := command.Register[C, R](env.Commands, fn); err != nil {
		return fmt.Errorf("module %q: register command: %w", module, err)
	}
	return nil
}

// RegisterQuery registers a pure read handler on env.
func RegisterQuery[Q, D any](env Env, module kernel.ModuleName, fn func(Q) (D, error)) error {
	if err := query.Register[Q, D](env.Queries, fn); err != nil {
		return fmt.Errorf("module %q: register query: %w", module, err)
	}
	return nil
}
