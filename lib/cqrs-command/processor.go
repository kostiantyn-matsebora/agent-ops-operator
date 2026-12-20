package command

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

// Execution is the handle Post returns: the command execution identifier
// (the task's UID) plus the queue and kind it was posted to. The caller
// tracks the execution by reading its status back with the ID.
type Execution struct {
	ID    string
	Queue cqrs.Queue
	Kind  cqrs.Kind
}

// entry is one registered command: its handler (the pure handler wrapped
// into the erased shape and run through the middleware chain), the payload
// type for dispatch, and the queue its async delivery uses.
type entry struct {
	handler     cqrs.HandlerFunc
	payloadType reflect.Type
	queue       cqrs.Queue
}

// Processor is the command processor. It runs a command now in the calling
// process (Send) or later through the async transport (Post). The caller
// chooses the mode by contract; registration carries the handler and the
// queue whose inventory policy governs async delivery. Handlers are pure
// business logic — payload in, result out, no context and no meta.
type Processor struct {
	transport  Transport
	middleware []cqrs.Middleware
	mu         sync.RWMutex
	registry   map[cqrs.Kind]*entry
}

// NewProcessor builds a processor over an async transport (nil for a
// sync-only processor) and an ordered middleware chain. With no middleware it
// installs the default chain (recovery + logging of every command). Supplying
// a chain replaces the default — omit cqrs.Log to disable logging.
func NewProcessor(t Transport, mw ...cqrs.Middleware) *Processor {
	if len(mw) == 0 {
		mw = cqrs.DefaultMiddleware()
	}
	return &Processor{transport: t, middleware: mw, registry: map[cqrs.Kind]*entry{}}
}

// Register registers a pure handler for a command kind. The handler receives
// only the payload C and returns R. The queue selects the async delivery
// policy from the transport's inventory; Send ignores it. A kind registers
// once.
func Register[C, R any](p *Processor, kind cqrs.Kind, queue cqrs.Queue, h func(C) (R, error)) error {
	if h == nil {
		return fmt.Errorf("command: kind %q needs a handler", kind)
	}
	wrapped := func(_ context.Context, req any) (any, error) {
		c, ok := req.(C)
		if !ok {
			return nil, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "payload type does not match the registered handler"}
		}
		return h(c)
	}
	e := &entry{
		handler:     cqrs.Chain(p.middleware, wrapped),
		payloadType: reflect.TypeOf((*C)(nil)).Elem(),
		queue:       queue,
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.registry[kind]; exists {
		return fmt.Errorf("command: kind %q is already registered", kind)
	}
	p.registry[kind] = e
	return nil
}

func (p *Processor) lookup(kind cqrs.Kind) *entry {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.registry[kind]
}

func unknownKind(kind cqrs.Kind) error {
	return &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no command registered for kind %q", kind)}
}

// Send runs a command's handler in the calling process and returns its typed
// result. It touches no async transport and creates no task. A repeated
// command id runs the handler again — sync commands are not deduplicated.
func Send[C, R any](p *Processor, ctx context.Context, cmd cqrs.Command[C]) (R, error) {
	var zero R
	e := p.lookup(cmd.Meta.Kind)
	if e == nil {
		return zero, unknownKind(cmd.Meta.Kind)
	}
	ctx = cqrs.WithInvocation(ctx, cqrs.Invocation{
		Kind: cmd.Meta.Kind, CommandID: cmd.Meta.CommandID,
		CorrelationID: cmd.Meta.CorrelationID, Queue: e.queue,
	})
	res, err := e.handler(ctx, cmd.Payload)
	if err != nil {
		return zero, err
	}
	r, ok := res.(R)
	if !ok {
		return zero, &cqrs.Error{Code: cqrs.CodeInternal, Detail: "result type does not match the call"}
	}
	return r, nil
}

// Post durably submits a command to the async transport and returns an
// execution handle. It answers once the command is accepted, not once it is
// performed. The payload travels as bytes; the Meta travels in the
// SubmitRequest. Delivery (dedup, lease, retry, ordering) is the transport's.
func Post[C any](p *Processor, ctx context.Context, cmd cqrs.Command[C]) (Execution, error) {
	e := p.lookup(cmd.Meta.Kind)
	if e == nil {
		return Execution{}, unknownKind(cmd.Meta.Kind)
	}
	if p.transport == nil {
		return Execution{}, &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: "no async transport configured"}
	}
	payload, err := json.Marshal(cmd.Payload)
	if err != nil {
		return Execution{}, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: err.Error()}
	}
	task, err := p.transport.Submit(ctx, SubmitRequest{
		Queue:     e.queue,
		Kind:      cmd.Meta.Kind,
		CommandID: cmd.Meta.CommandID,
		Key:       cmd.Meta.Key,
		Payload:   payload,
	})
	if err != nil {
		return Execution{}, err
	}
	return Execution{ID: task.UID, Queue: e.queue, Kind: cmd.Meta.Kind}, nil
}

// Dispatch is the consumer-side handler: it runs the registered handler for
// a claimed task's kind, unmarshalling the payload back into the registered
// type. It is registration-driven — there is no per-kind switch. A consumer
// pool claims from a queue and calls Dispatch; the processor routes by kind.
func (p *Processor) Dispatch(ctx context.Context, task Task) error {
	e := p.lookup(task.Kind)
	if e == nil {
		return unknownKind(task.Kind)
	}
	payload := reflect.New(e.payloadType).Interface()
	if err := json.Unmarshal(task.Payload, payload); err != nil {
		return &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: err.Error()}
	}
	ctx = cqrs.WithInvocation(ctx, cqrs.Invocation{
		Kind: task.Kind, CommandID: task.CommandID, Queue: task.Queue,
	})
	_, err := e.handler(ctx, reflect.ValueOf(payload).Elem().Interface())
	return err
}