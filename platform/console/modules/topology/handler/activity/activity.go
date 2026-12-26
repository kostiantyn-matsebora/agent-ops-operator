// Package activity is the topology module's query for recent hops: one page of
// the activity window after a cursor.
package activity

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/contract"
)

// Limits on one page.
const (
	DefaultLimit = 500
	MaxLimit     = 5000
)

// Window reads the one activity feed.
type Window interface {
	Since(cursor string, limit int) []kernel.ActivityEvent
	Cursor() string
	Health() kernel.StreamHealth
}

// Handler answers the activity query.
type Handler struct{ window Window }

// New builds the handler.
func New(window Window) *Handler { return &Handler{window: window} }

// Handle returns up to limit events after cursor. A limit outside 1..MaxLimit is
// DefaultLimit.
func (h *Handler) Handle(cursor string, limit int) contract.Activity {
	if limit <= 0 || limit > MaxLimit {
		limit = DefaultLimit
	}
	events := h.window.Since(cursor, limit)
	if events == nil {
		events = []kernel.ActivityEvent{}
	}
	return contract.Activity{Events: events, Cursor: h.window.Cursor(), Stream: h.window.Health()}
}
