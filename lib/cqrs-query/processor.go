// Package query is the query processor: a registry of pure read handlers run
// in the calling process. A query leaves no task and touches no async
// transport — it is a synchronous read. The module requires cqrs and never
// cqrs-command (design D5): a query cannot reach the command machinery.
package query

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

// entry is one registered query: its handler (the pure handler wrapped into
// the erased shape and run through the middleware chain) and the params type.
type entry struct {
	handler    cqrs.HandlerFunc
	paramsType reflect.Type
}

// Processor is the query processor. It runs a query's handler in the calling
// process and returns a typed response. Handlers are pure business logic —
// params in, data out, no context and no meta.
type Processor struct {
	middleware []cqrs.Middleware
	mu         sync.RWMutex
	registry   map[cqrs.Kind]*entry
}

// NewProcessor builds a query processor with an ordered middleware chain. With
// no middleware it installs the default chain (recovery + logging of every
// query). Supplying a chain replaces the default — omit cqrs.Log to disable
// logging.
func NewProcessor(mw ...cqrs.Middleware) *Processor {
	if len(mw) == 0 {
		mw = cqrs.DefaultMiddleware()
	}
	return &Processor{middleware: mw, registry: map[cqrs.Kind]*entry{}}
}

// Register registers a pure handler for a query kind. The handler receives
// only the params Q and returns the data D. A kind registers once.
func Register[Q, D any](p *Processor, kind cqrs.Kind, h func(Q) (D, error)) error {
	if h == nil {
		return fmt.Errorf("query: kind %q needs a handler", kind)
	}
	wrapped := func(_ context.Context, req any) (any, error) {
		q, ok := req.(Q)
		if !ok {
			return nil, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "params type does not match the registered handler"}
		}
		return h(q)
	}
	e := &entry{
		handler:    cqrs.Chain(p.middleware, wrapped),
		paramsType: reflect.TypeOf((*Q)(nil)).Elem(),
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.registry[kind]; exists {
		return fmt.Errorf("query: kind %q is already registered", kind)
	}
	p.registry[kind] = e
	return nil
}

// Execute runs a query's handler in the calling process and returns its typed
// response. A refusal carries an error and no data. A paginated result that
// implements cqrs.Paged reports its own page, which the response echoes. The
// returned error is non-nil for a refusal or an unregistered kind; the
// response's Err mirrors a handler refusal.
func Execute[Q, D any](p *Processor, ctx context.Context, q cqrs.Query[Q]) (cqrs.QueryResponse[D], error) {
	p.mu.RLock()
	e := p.registry[q.Kind]
	p.mu.RUnlock()
	if e == nil {
		err := &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no query registered for kind %q", q.Kind)}
		return cqrs.QueryResponse[D]{Err: err}, err
	}
	ctx = cqrs.WithInvocation(ctx, cqrs.Invocation{Kind: q.Kind})
	res, err := e.handler(ctx, q.Params)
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
	if qe, ok := err.(*cqrs.Error); ok {
		return qe
	}
	return &cqrs.Error{Code: cqrs.CodeInternal, Detail: err.Error()}
}