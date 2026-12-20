package cqrs

import (
	"fmt"
	"reflect"
)

// The base message contracts (design D10/D12): what a command, a query and
// a query response carry. They are Go types, independent of any port — the
// existing routes keep their wire shapes. There is no sum-type command
// response: Send returns the typed result, Post returns an Execution handle
// (in cqrs-command), so a caller never branches on an outcome field.
//
// Handlers are pure business logic: they receive the PAYLOAD only (C or Q),
// never the Meta and never a context. The processor and middleware own the
// context and the Meta.

// Meta is what every command carries alongside its payload: its kind, a
// command id the caller can repeat, an ordering key and a correlation id.
// The processor reads Meta for routing and dedup. The handler never sees it.
type Meta struct {
	Kind          Kind
	CommandID     CommandID
	Key           Key
	CorrelationID string
}

// Command is a typed command: its Meta plus a typed payload. The trigger
// builds it; the processor strips Meta before calling the handler, which
// receives only Payload.
type Command[C any] struct {
	Meta    Meta
	Payload C
}

// Query is a typed query: its kind plus typed parameters. Pagination params
// live in Params (the handler may need them). The handler receives only
// Params; the processor reads Kind for routing.
type Query[Q any] struct {
	Kind   Kind
	Params Q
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
// A code OUTSIDE the closed set is refused, never silently rewritten.
type Error struct {
	Code   ErrorCode
	Detail string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return string(e.Code) + ": " + e.Detail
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
		return fmt.Errorf("cqrs: a refusal carries no data")
	}
	return nil
}