package query

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

// streamEntry is one registered streaming query: its feed-opening handler and
// the params type (the routing key).
type streamEntry struct {
	open       func(ctx context.Context, params any) (any, error)
	paramsType reflect.Type
	typeName   cqrs.Kind
}

// RegisterStream registers a streaming query handler. Unlike a sync query
// whose result is a value, a streaming query's result is a LIVE FEED whose
// lifetime is the connection: the handler therefore receives the connection
// context (its lifecycle, not business meta) plus the params payload, and
// returns a channel of events it closes over its event source. The type is
// the routing key.
func RegisterStream[Q, E any](p *Processor, h func(ctx context.Context, q Q) (<-chan E, error)) error {
	if h == nil {
		return errors.New("query: a stream registration needs a handler")
	}
	t := reflect.TypeOf((*Q)(nil)).Elem()
	open := func(ctx context.Context, params any) (any, error) {
		q, ok := params.(Q)
		if !ok {
			return nil, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "params type does not match the registered stream handler"}
		}
		feed, err := h(ctx, q)
		if err != nil {
			return nil, err
		}
		return feed, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.streams == nil {
		p.streams = map[reflect.Type]*streamEntry{}
	}
	if _, exists := p.streams[t]; exists {
		return fmt.Errorf("query: stream type %s is already registered", t)
	}
	p.streams[t] = &streamEntry{open: open, paramsType: t, typeName: cqrs.Kind(t.String())}
	return nil
}

// ExecuteStream runs a streaming query's handler and returns its feed. The
// transport propagates the connection context; the feed closes when the
// handler's source ends or the context is done.
//
//nolint:revive // context-as-argument: published signature, cqrs-http calls it with the processor first
func ExecuteStream[Q, E any](p *Processor, ctx context.Context, q Q) (<-chan E, error) {
	t := reflect.TypeOf(q)
	p.mu.RLock()
	e := p.streams[t]
	p.mu.RUnlock()
	if e == nil {
		return nil, &cqrs.Error{Code: cqrs.CodeNotFound, Detail: fmt.Sprintf("no stream registered for type %s", t)}
	}
	ctx = cqrs.WithInvocation(ctx, cqrs.Invocation{Kind: e.typeName})
	res, err := e.open(ctx, q)
	if err != nil {
		return nil, err
	}
	feed, ok := res.(<-chan E)
	if !ok {
		return nil, &cqrs.Error{Code: cqrs.CodeInternal, Detail: "feed type does not match the call"}
	}
	return feed, nil
}
