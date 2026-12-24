// Package query is the query processor: a registry of pure read handlers run
// in the calling process. A query leaves no task and touches no async
// transport — it is a synchronous read. The module requires cqrs and never
// cqrs-command (design D5): a query cannot reach the command machinery.
//
// The call carries the params payload only; the type is the routing key. The
// handler is pure business logic — params in, data out, no context, no meta.
package query

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

// entry is one registered query: its handler (the pure handler wrapped into
// the erased shape and run through the middleware chain) and the params type
// (the routing key).
type entry struct {
	handler    cqrs.HandlerFunc
	paramsType reflect.Type
	typeName   cqrs.Kind
}

// Processor is the query processor. It runs a query's handler in the calling
// process and returns a typed response. The caller passes the params only.
type Processor struct {
	middleware []cqrs.Middleware
	baseCtx    context.Context
	mu         sync.RWMutex
	registry   map[reflect.Type]*entry
	streams    map[reflect.Type]*streamEntry
}

// NewProcessor builds a query processor with an ordered middleware chain. With
// no middleware it installs the default chain (recovery + logging of every
// query). Supplying a chain replaces the default — omit cqrs.Log to disable
// logging.
func NewProcessor(mw ...cqrs.Middleware) *Processor {
	if len(mw) == 0 {
		mw = cqrs.DefaultMiddleware()
	}
	return &Processor{middleware: mw, baseCtx: context.Background(), registry: map[reflect.Type]*entry{}}
}

// Register registers a pure read handler. The query type is the handler's
// input type — the routing key. A type registers once.
func Register[Q, D any](p *Processor, h func(Q) (D, error)) error {
	if h == nil {
		return errors.New("query: a registration needs a handler")
	}
	t := reflect.TypeOf((*Q)(nil)).Elem()
	wrapped := func(_ context.Context, req any) (any, error) {
		q, ok := req.(Q)
		if !ok {
			return nil, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "params type does not match the registered handler"}
		}
		return h(q)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.registry[t]; exists {
		return fmt.Errorf("query: type %s is already registered", t)
	}
	p.registry[t] = &entry{handler: cqrs.Chain(p.middleware, wrapped), paramsType: t, typeName: cqrs.Kind(t.String())}
	return nil
}

// Execute runs a query's handler in the calling process and returns its typed
// response. The caller passes the params only. A refusal carries an error and
// no data. A paginated result implementing cqrs.Paged reports its own page,
// which the response echoes.
func Execute[Q, D any](p *Processor, q Q) (cqrs.QueryResponse[D], error) {
	return ExecuteWithContext[Q, D](p, p.baseCtx, q)
}

// ExecuteWithContext is the transport-facing Execute: the transport propagates
// its context. The domain caller uses Execute and never sees a context.
//
//nolint:revive // context-as-argument: published signature, the manager calls it with the processor first
func ExecuteWithContext[Q, D any](p *Processor, ctx context.Context, q Q) (cqrs.QueryResponse[D], error) {
	t := reflect.TypeOf(q)
	p.mu.RLock()
	e := p.registry[t]
	p.mu.RUnlock()
	if e == nil {
		err := &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no query registered for type %s", t)}
		return cqrs.QueryResponse[D]{Err: err}, err
	}
	ctx = cqrs.WithInvocation(ctx, cqrs.Invocation{Kind: e.typeName})
	res, err := e.handler(ctx, q)
	if err != nil {
		qe := toError(err)
		return cqrs.QueryResponse[D]{Err: qe}, qe
	}
	data, ok := res.(D)
	if !ok {
		err := &cqrs.Error{Code: cqrs.CodeInternal, Detail: "result type does not match the call"}
		return cqrs.QueryResponse[D]{Err: err}, err
	}
	resp := cqrs.QueryResponse[D]{Data: data}
	if paged, ok := res.(cqrs.Paged); ok {
		resp.Page = paged.PageInfo()
	}
	return resp, nil
}

func toError(err error) *cqrs.Error {
	var qe *cqrs.Error
	if errors.As(err, &qe) {
		return qe
	}
	return cqrs.Wrap(cqrs.CodeInternal, err.Error(), err)
}
