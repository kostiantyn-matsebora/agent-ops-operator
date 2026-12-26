// Package trigger is the topology module's HTTP door: it decodes a request, runs
// one use case and encodes the answer. It holds no rule.
package trigger

import (
	"net/http"
	"strconv"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/topology/contract"
)

const (
	paramWindowSeconds = "windowSeconds"
	paramLimit         = "limit"
	paramSince         = "since"
)

// Graph runs the graph query.
type Graph interface {
	Handle(window time.Duration) contract.Graph
}

// Activity runs the activity query.
type Activity interface {
	Handle(cursor string, limit int) contract.Activity
}

// GraphRoute is GET /api/topology/graph.
func GraphRoute(g Graph) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, http.StatusOK, g.Handle(windowFrom(r)))
	})
}

// ActivityRoute is GET /api/topology/activity.
func ActivityRoute(a Activity) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get(paramLimit))
		core.WriteJSON(w, http.StatusOK, a.Handle(q.Get(paramSince), limit))
	})
}

// windowFrom reads the traffic window; zero lets the handler default it.
func windowFrom(r *http.Request) time.Duration {
	secs, err := strconv.Atoi(r.URL.Query().Get(paramWindowSeconds))
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}
