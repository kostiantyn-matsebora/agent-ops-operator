// Package trigger is the overview module's HTTP door: it decodes a request, runs
// one use case and encodes the answer. It holds no rule.
package trigger

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/overview/handler/history"
)

const (
	pathChart          = "chart"
	paramWindowSeconds = "windowSeconds"
)

// Summary runs the overview query.
type Summary interface {
	Handle(ctx context.Context) contract.Overview
}

// History runs the chart queries.
type History interface {
	Charts() contract.Charts
	Chart(ctx context.Context, name string, window time.Duration) (contract.History, error)
}

// Overview is GET /api/overview/summary.
func Overview(s Summary) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, http.StatusOK, s.Handle(r.Context()))
	})
}

// Charts is GET /api/overview/charts.
func Charts(h History) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		core.WriteJSON(w, http.StatusOK, h.Charts())
	})
}

// Chart is GET /api/overview/charts/{chart}.
//
// With no backend it answers 501 with the reason and the value to set, not 200
// with an empty series, which the UI could only render as "there was no traffic".
func Chart(h History) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue(pathChart)
		res, err := h.Chart(r.Context(), name, windowFrom(r))
		switch {
		case err == nil:
			core.WriteJSON(w, http.StatusOK, res)
		case errors.Is(err, history.ErrUnknownChart):
			core.WriteError(w, http.StatusNotFound, "unknown chart "+name)
		case errors.Is(err, history.ErrNoBackend):
			core.WriteJSON(w, http.StatusNotImplemented, map[string]any{
				"error":     err.Error(),
				"fix":       "set console.metrics.url to a Prometheus/VictoriaMetrics query endpoint",
				"available": false,
			})
		default:
			core.WriteJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "available": true})
		}
	})
}

// windowFrom reads the requested window; zero lets the handler default it.
func windowFrom(r *http.Request) time.Duration {
	secs, err := strconv.Atoi(r.URL.Query().Get(paramWindowSeconds))
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}
