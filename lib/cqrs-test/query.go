package cqrstest

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	query "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-query"
)

// QueryHarness is a query processor wired for tests. A query test registers a
// pure read handler and calls ExecuteQuery, then asserts the response.
type QueryHarness struct {
	T         *testing.T
	Processor *query.Processor
}

// NewQueryHarness builds a wired query processor with the caller's middleware
// (the default chain when none is given).
func NewQueryHarness(t *testing.T, mw ...cqrs.Middleware) *QueryHarness {
	t.Helper()
	return &QueryHarness{T: t, Processor: query.NewProcessor(mw...)}
}

// RegisterQuery registers a pure read handler. The query type is the key.
func RegisterQuery[Q, D any](h *QueryHarness, fn func(Q) (D, error)) {
	h.T.Helper()
	if err := query.Register[Q, D](h.Processor, fn); err != nil {
		h.T.Fatalf("register query: %v", err)
	}
}

// ExecuteQuery is the magic method: it runs the registered read handler on the
// params payload and returns the typed response.
func ExecuteQuery[Q, D any](h *QueryHarness, q Q) (cqrs.QueryResponse[D], error) {
	return query.Execute[Q, D](h.Processor, q)
}
