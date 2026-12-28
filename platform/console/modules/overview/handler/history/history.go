// Package history is the overview module's use cases for the optional metrics
// backend: which charts exist and one chart over a window.
package history

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/domain"
)

// DefaultWindow is the history window when the caller names none.
const DefaultWindow = 6 * time.Hour

// queryTimeout bounds one range query.
const queryTimeout = 20 * time.Second

var (
	// ErrUnknownChart is returned for a chart name the console does not offer.
	ErrUnknownChart = errors.New("unknown chart")
	// ErrNoBackend is returned when no metrics backend is configured, so windows
	// beyond the activity buffer are unavailable.
	ErrNoBackend = errors.New("no metrics backend is configured, so windows beyond the activity buffer are unavailable")
)

// Backend is the metrics backend.
type Backend interface {
	Available() bool
	QueryRange(ctx context.Context, query string, window, step time.Duration) ([]contract.Series, error)
}

// Handler answers the chart queries.
type Handler struct {
	backend    Backend
	liveEvents func() int
}

// New builds the handler. liveEvents reports how many events the live buffer
// holds, where live detail stops and aggregates begin.
func New(backend Backend, liveEvents func() int) *Handler {
	return &Handler{backend: backend, liveEvents: liveEvents}
}

// Charts lists what the backend can answer.
func (h *Handler) Charts() contract.Charts {
	return contract.Charts{
		Available: h.backend.Available(), Charts: domain.ChartNames(), LiveWindowSeconds: h.liveEvents(),
	}
}

// Chart runs one named chart over a window (DefaultWindow when zero). With no
// backend it answers ErrNoBackend, never an empty series the UI could only render
// as "there was no traffic".
func (h *Handler) Chart(ctx context.Context, name string, window time.Duration) (contract.History, error) {
	query, ok := domain.ChartQuery(name)
	if !ok {
		return contract.History{}, fmt.Errorf("%w %s", ErrUnknownChart, name)
	}
	if !h.backend.Available() {
		return contract.History{}, ErrNoBackend
	}
	if window <= 0 {
		window = DefaultWindow
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	series, err := h.backend.QueryRange(ctx, query, window, domain.StepFor(window))
	if err != nil {
		return contract.History{}, fmt.Errorf("query chart %s: %w", name, err)
	}
	return contract.History{Chart: name, WindowSeconds: window.Seconds(), Series: series, Aggregate: true, Available: true}, nil
}
