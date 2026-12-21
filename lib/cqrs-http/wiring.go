package httptransport

import (
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

// Processors holds the two processors an application wires once. Constructing
// them, mounting their routes and opening their transport is the same plumbing
// in every application, so it lives here — an application supplies only its
// handlers, its decode/encode pair per route, and its route table.
type Processors struct {
	Commands *command.Processor
	Queries  *query.Processor
}

// NewProcessors constructs both processors with the given middleware (the
// default Recover+Log pair when none is given). The command processor is bound
// to the transport narrowed to lane — the nil check and the Bind are the same
// plumbing in every application, so they live here; an application passes only
// its own transport and queue name. A nil transport yields a processor with no
// async backend (sync commands and queries still work).
func NewProcessors(t command.Transport, lane command.Queue, mw ...cqrs.Middleware) *Processors {
	if t != nil {
		t = command.Bind(t, lane)
	}
	return &Processors{
		Commands: command.NewProcessor(t, mw...),
		Queries:  query.NewProcessor(mw...),
	}
}

// MountSync registers a synchronous command route on the mux.
func MountSync[C any, R any](mux *http.ServeMux, method, pattern string, p *command.Processor, decode func(*http.Request) (C, error), encode func(http.ResponseWriter, R)) {
	mux.HandleFunc(method+" "+pattern, Sync(p, decode, encode))
}

// MountAsync registers an accept-and-process command route on the mux.
func MountAsync[C any](mux *http.ServeMux, method, pattern string, p *command.Processor, decode func(*http.Request) (C, error), location func(command.Execution) string, encode func(http.ResponseWriter, command.Execution)) {
	mux.HandleFunc(method+" "+pattern, Async(p, decode, location, encode))
}

// MountQuery registers a query route on the mux.
func MountQuery[Q any, D any](mux *http.ServeMux, method, pattern string, p *query.Processor, decode func(*http.Request) (Q, error), encode func(http.ResponseWriter, cqrs.QueryResponse[D])) {
	mux.HandleFunc(method+" "+pattern, Query(p, decode, encode))
}