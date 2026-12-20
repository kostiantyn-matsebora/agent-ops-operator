package cqrs

import (
	"fmt"
	"reflect"
)

// The base message contracts (design D10): what a command, a query and a
// query response carry. They are Go types, independent of any port — the
// existing routes keep their wire shapes. There is no sum-type command
// response: Send returns the typed result, Post returns an Execution handle
// (in cqrs-command), so a caller never branches on an outcome field.

// Meta is what every command carries: its kind, a command id the caller
// can repeat, an ordering key and a correlation id. The payload is the
// typed command struct itself — bytes only on the transport.
type Meta struct {
	Kind          Kind
	CommandID     CommandID
	Key           Key
	CorrelationID string
}

// Command is a typed command. A concrete command carries its Meta (by a
// field named Base, since a field and a method cannot share one name) and
// its own typed payload fields.
type Command interface {
	Meta() Meta
}

// PageRequest is what a query asks for: a limit and an offset. Zero limit
// means the handler's own default, never "no rows".
type PageRequest struct {
	Limit  int
	Offset int
}

// Query is a typed query: its kind, its parameters (the struct itself) and
// a page request.
type Query interface {
	QueryKind() Kind
	Page() PageRequest
}

// Page is what a query response returns: the limit and offset it honoured
// and the total the read model holds.
type Page struct {
	Limit  int
	Offset int
	Total  int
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