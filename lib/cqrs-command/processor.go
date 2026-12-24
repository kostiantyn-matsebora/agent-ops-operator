package command

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

// Execution is the handle Post returns: the command execution identifier
// (the task's UID), its kind, and the invocation tag it was accepted under.
// The caller tracks it by reading its status back with the ID. It carries no
// queue — the queue is the transport's.
type Execution struct {
	ID           string
	Kind         cqrs.Kind
	InvocationID string
}

// entry is one registered command: its handler (the pure handler wrapped into
// the erased shape and run through the middleware chain), the payload type
// (the routing key) and the type's name (the kind label on a task record).
type entry struct {
	handler     cqrs.HandlerFunc
	payloadType reflect.Type
	typeName    cqrs.Kind
}

// Processor is the command processor. It runs a command now in the calling
// process (Send) or later through the async transport (Post). The caller
// chooses the lane by contract and passes the payload only. The processor
// routes by the payload's type, derives the Meta, and propagates the context
// from the transport. It is bound to a lane-bound transport (see Bind) and
// never names a queue. Handlers are pure: payload in, result out.
type Processor struct {
	transport  Transport
	middleware []cqrs.Middleware
	baseCtx    context.Context
	mu         sync.RWMutex
	registry   map[reflect.Type]*entry
	routes     map[reflect.Type]func(any) string
	names      map[cqrs.Kind]reflect.Type
}

// NewProcessor builds a processor over a lane-bound async transport (nil for
// a sync-only processor) and an ordered middleware chain. With no middleware
// it installs the default chain (recovery + logging of every command).
// Supplying a chain replaces the default — omit cqrs.Log to disable logging.
func NewProcessor(t Transport, mw ...cqrs.Middleware) *Processor {
	if len(mw) == 0 {
		mw = cqrs.DefaultMiddleware()
	}
	return &Processor{
		transport: t, middleware: mw, baseCtx: context.Background(),
		registry: map[reflect.Type]*entry{},
		routes:   map[reflect.Type]func(any) string{},
		names:    map[cqrs.Kind]reflect.Type{},
	}
}

// Register registers a pure handler. The command type is the handler's input
// type — the routing key. No kind, no queue, no delivery: registration is
// mode-agnostic. A type registers once.
func Register[C, R any](p *Processor, h func(C) (R, error)) error {
	if h == nil {
		return errors.New("command: a registration needs a handler")
	}
	return register(p, reflect.TypeOf((*C)(nil)).Elem(), func(_ context.Context, req any) (any, error) {
		c, ok := req.(C)
		if !ok {
			return nil, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "payload type does not match the registered handler"}
		}
		return h(c)
	})
}

// RegisterWithContext is the registration for a handler that needs the
// invocation context — the async consumer's per-task timeout and lease, or a
// transported request's cancellation. A sync handler stays pure (Register,
// payload only); a lifecycle-bound handler takes the ctx the transport
// propagates through Dispatch/SendWithContext.
func RegisterWithContext[C, R any](p *Processor, h func(context.Context, C) (R, error)) error {
	if h == nil {
		return errors.New("command: a registration needs a handler")
	}
	return register(p, reflect.TypeOf((*C)(nil)).Elem(), func(ctx context.Context, req any) (any, error) {
		c, ok := req.(C)
		if !ok {
			return nil, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "payload type does not match the registered handler"}
		}
		return h(ctx, c)
	})
}

// register installs one handler under its payload type, the shared mechanic
// of Register and RegisterWithContext.
func register(p *Processor, t reflect.Type, handler cqrs.HandlerFunc) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.registry[t]; exists {
		return fmt.Errorf("command: type %s is already registered", t)
	}
	name := cqrs.Kind(t.String())
	p.registry[t] = &entry{handler: cqrs.Chain(p.middleware, handler), payloadType: t, typeName: name}
	p.names[name] = t
	return nil
}

// Route wires the ordering key for a command type — infra, separate from the
// handler. The extractor returns the key that scopes convoy ordering (same
// key serializes, different keys run parallel). A type with no Route has no
// ordering. The queue is never named here; it is the transport's.
func Route[C any](p *Processor, key func(C) string) error {
	if key == nil {
		return errors.New("command: a route needs a key extractor")
	}
	t := reflect.TypeOf((*C)(nil)).Elem()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.routes[t] = func(req any) string {
		c, ok := req.(C)
		if !ok {
			return "" // never reached: routes are looked up by the command's own type
		}
		return key(c)
	}
	return nil
}

func (p *Processor) lookup(t reflect.Type) *entry {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.registry[t]
}

func unknownType(t reflect.Type) error {
	return &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no command registered for type %s", t)}
}

// Send runs a command's handler in the calling process and returns its typed
// result. The caller passes the payload only. It touches no async transport
// and creates no task; a repeated command runs the handler again (sync is not
// deduplicated). The context is the processor's base context.
func Send[C, R any](p *Processor, cmd C) (R, error) {
	return SendWithContext[C, R](p, p.baseCtx, cmd)
}

// SendWithContext is the transport-facing Send: the transport (HTTP, consumer)
// propagates its context. The domain caller uses Send and never sees a context.
func SendWithContext[C, R any](p *Processor, ctx context.Context, cmd C) (R, error) { //nolint:revive // exported, ctx follows the processor by design: callers in other modules pin this order
	var zero R
	t := reflect.TypeOf(cmd)
	e := p.lookup(t)
	if e == nil {
		return zero, unknownType(t)
	}
	ctx = cqrs.WithInvocation(ctx, cqrs.Invocation{Kind: e.typeName})
	res, err := e.handler(ctx, cmd)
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
// execution handle. The caller passes the payload only; the processor derives
// the Meta (ordering key from Route, a generated command id) and submits to
// its bound lane. It answers once accepted, not once performed.
func Post[C any](p *Processor, cmd C) (Execution, error) {
	return PostWithContext[C](p, p.baseCtx, cmd)
}

// PostWithContext is the transport-facing Post: the transport propagates its
// context and may supply an idempotency key (the dedup command id). The domain
// caller uses Post.
func PostWithContext[C any](p *Processor, ctx context.Context, cmd C) (Execution, error) { //nolint:revive // exported, ctx follows the processor by design: callers in other modules pin this order
	execs, err := postBatch(ctx, p, []C{cmd}, newInvocationID())
	if len(execs) > 0 {
		return execs[0], err
	}
	return Execution{}, err
}

// PostBatch durably submits a batch of commands under ONE invocation tag, in
// slice order (a cascade's members before its parent). A failure partway is
// not rolled back — the bus has no multi-task transaction — so the caller gets
// the executions accepted before the error, alongside the error itself.
func PostBatch[C any](p *Processor, cmds []C) ([]Execution, error) {
	return PostBatchWithContext(p, p.baseCtx, cmds)
}

// PostBatchWithContext is the transport-facing PostBatch.
func PostBatchWithContext[C any](p *Processor, ctx context.Context, cmds []C) ([]Execution, error) { //nolint:revive // exported, ctx follows the processor by design: callers in other modules pin this order
	return postBatch(ctx, p, cmds, newInvocationID())
}

func postBatch[C any](ctx context.Context, p *Processor, cmds []C, invocationID string) ([]Execution, error) {
	execs := make([]Execution, 0, len(cmds))
	for _, cmd := range cmds {
		exec, err := postOne(ctx, p, cmd, invocationID)
		if err != nil {
			return execs, err
		}
		execs = append(execs, exec)
	}
	return execs, nil
}

// postOne submits one command of a batch under invocationID.
func postOne[C any](ctx context.Context, p *Processor, cmd C, invocationID string) (Execution, error) {
	t := reflect.TypeOf(cmd)
	e := p.lookup(t)
	if e == nil {
		return Execution{}, unknownType(t)
	}
	if p.transport == nil {
		return Execution{}, &cqrs.Error{Code: cqrs.CodeUnavailable, Detail: "no async transport configured"}
	}
	commandID := commandIDFor(ctx, cmd)
	payload, err := json.Marshal(cmd)
	if err != nil {
		return Execution{}, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: err.Error()}
	}
	task, err := p.transport.Submit(ctx, SubmitRequest{
		Kind:         e.typeName,
		CommandID:    commandID,
		Key:          p.orderingKey(t, cmd, commandID),
		Payload:      payload,
		InvocationID: invocationID,
	})
	if err != nil {
		return Execution{}, err
	}
	return Execution{ID: task.UID, Kind: e.typeName, InvocationID: invocationID}, nil
}

// commandIDFor is the dedup id of one post: generated, unless the context
// carries an idempotency key. A command that names its own dedup key
// overrides both: the domain derives a stable id (a close of one
// conversation life, a delete of one node) so a retry inside the dedup
// window suppresses the repeat.
func commandIDFor(ctx context.Context, cmd any) cqrs.CommandID {
	commandID := newCommandID()
	if key, ok := cqrs.IdempotencyKeyFrom(ctx); ok {
		commandID = cqrs.CommandID(key)
	}
	if ik, ok := cmd.(interface{ IdempotencyKey() string }); ok {
		if key := ik.IdempotencyKey(); key != "" {
			commandID = cqrs.CommandID(key)
		}
	}
	return commandID
}

// orderingKey is the key Route extracts for t, or, with no Route, a key
// unique to the command, so nothing is ordered by default.
func (p *Processor) orderingKey(t reflect.Type, cmd any, commandID cqrs.CommandID) cqrs.Key {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if extract, ok := p.routes[t]; ok {
		return cqrs.Key(extract(cmd))
	}
	return cqrs.Key(commandID)
}

// Dispatch is the consumer-side handler: it runs the registered handler for a
// claimed task's kind, unmarshalling the payload back into the registered
// type. Registration-driven — no per-kind switch. The consumer pool claims
// from the bound lane and calls Dispatch.
func (p *Processor) Dispatch(ctx context.Context, task Task) error {
	p.mu.RLock()
	t, ok := p.names[task.Kind]
	var e *entry
	if ok {
		e = p.registry[t]
	}
	p.mu.RUnlock()
	if e == nil {
		return &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no command registered for kind %q", task.Kind)}
	}
	payload := reflect.New(e.payloadType).Interface()
	if err := json.Unmarshal(task.Payload, payload); err != nil {
		return &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: err.Error()}
	}
	ctx = cqrs.WithInvocation(ctx, cqrs.Invocation{Kind: task.Kind, CommandID: task.CommandID, UID: task.UID})
	_, err := e.handler(ctx, reflect.ValueOf(payload).Elem().Interface())
	return err
}

// Accept durably submits a batch of pre-built requests under ONE invocation
// tag, in slice order (a cascade's members before its parent). It is the
// generic accept mechanic: the caller derives each request's queue, kind,
// command id and ordering key (domain logic), Accept stamps the shared
// invocation tag and submits. A failure partway is not rolled back — the bus
// has no multi-task transaction — so the caller gets the executions accepted
// before the error, alongside the error itself.
func Accept(ctx context.Context, t Transport, reqs ...SubmitRequest) ([]Execution, error) {
	invocationID := newInvocationID()
	execs := make([]Execution, 0, len(reqs))
	for _, req := range reqs {
		req.InvocationID = invocationID
		task, err := t.Submit(ctx, req)
		if err != nil {
			return execs, err
		}
		execs = append(execs, Execution{ID: task.UID, Kind: req.Kind, InvocationID: invocationID})
	}
	return execs, nil
}

func newCommandID() cqrs.CommandID {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return cqrs.CommandID(hex.EncodeToString(b[:]))
}

func newInvocationID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "inv-" + hex.EncodeToString(b[:])
}
