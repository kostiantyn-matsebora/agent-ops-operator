// Package trigger is the queues module's door: the snapshot route and the live
// feed that re-sends it. It holds no rule.
package trigger

import (
	"context"
	"net/http"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/queues/contract"
)

// FeedInterval is how often the live feed re-reads the queues. The delivery
// queue lives in the manager's memory with no watch to subscribe to, so polling
// HERE rather than in every browser is the whole reason the backend holds this.
const FeedInterval = 5 * time.Second

// Event is the stream event carrying a fresh snapshot.
const Event = "queues"

// Snapshot runs the queues query.
type Snapshot interface {
	Handle(ctx context.Context) contract.Queues
}

// Summary is GET /api/queues/summary.
func Summary(s Snapshot) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		core.WriteJSON(w, http.StatusOK, s.Handle(r.Context()))
	})
}

// Feed emits a snapshot every FeedInterval until the connection ends.
func Feed(s Snapshot, every time.Duration) core.Feed {
	return func(ctx context.Context, _ *http.Request, emit core.Emit) {
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !emit(Event, s.Handle(ctx)) {
					return
				}
			}
		}
	}
}
