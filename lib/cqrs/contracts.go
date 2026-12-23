package cqrs

import (
	"errors"
	"fmt"
	"reflect"
)

// The base contracts (design D10/D16). A command or query is a typed payload;
// the call carries the payload only. The processor derives the Meta and
// propagates the context — the caller and the handler never see either.
//
// Handlers are pure business logic: payload in, result out. No context, no
// meta, no queue. The type of the payload is the routing key.

// Meta is the delivery and tracing identity the PROCESSOR derives, never the
// caller: an ordering key (from the Route extractor), a command id (from the
// transport's idempotency key, else generated) and a correlation id (from the
// transport's trace context). The handler never sees it.
type Meta struct {
	CommandID     CommandID
	Key           Key
	CorrelationID string
}

// PageRequest is a limit and an offset. Zero limit means the handler's own
// default, never "no rows".
type PageRequest struct {
	Limit  int
	Offset int
}

// Page is what a query response returns: the limit and offset it honoured
// and the total the read model holds.
type Page struct {
	Limit  int
	Offset int
	Total  int
}

// Paged is a query result that knows its own page. A paginated query returns
// a result implementing it; the processor echoes its page into the response.
// A handler stays pure — it returns its data, and the data carries its page.
type Paged interface {
	PageInfo() Page
}

// Error is a refusal: a code from the closed set of seven, and a detail.
// A code OUTSIDE the closed set is refused, never silently rewritten. It may
// carry the underlying cause so errors.Is still reaches the domain error a
// handler returned.
type Error struct {
	Code   ErrorCode
	Detail string
	cause  error
}

// Wrap builds an Error that keeps the underlying cause reachable through
// errors.Is/errors.As.
func Wrap(code ErrorCode, detail string, cause error) *Error {
	return &Error{Code: code, Detail: detail, cause: cause}
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return string(e.Code) + ": " + e.Detail
}

// Unwrap exposes the underlying cause, if any.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Validate refuses a code outside the closed set of seven.
func (e *Error) Validate() error {
	if e == nil {
		return nil
	}
	if !KnownCode(e.Code) {
		return fmt.Errorf("cqrs: error code %q is outside the closed set", e.Code)
	}
	return nil
}

// QueryResponse is a query's answer: the typed data and the page it
// returns, with the total. A refusal carries an error and NO data.
type QueryResponse[D any] struct {
	Data D
	Page Page
	Err  *Error
}

// Validate refuses a response carrying both data and an error, or an error
// outside the closed code set.
func (r QueryResponse[D]) Validate() error {
	if err := r.Err.Validate(); err != nil {
		return err
	}
	if r.Err != nil && !reflect.ValueOf(r.Data).IsZero() {
		return errors.New("cqrs: a refusal carries no data")
	}
	return nil
}
