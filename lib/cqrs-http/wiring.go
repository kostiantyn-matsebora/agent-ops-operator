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
// to the transport; the query processor needs none.
func NewProcessors(t command.Transport, mw ...cqrs.Middleware) *Processors {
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