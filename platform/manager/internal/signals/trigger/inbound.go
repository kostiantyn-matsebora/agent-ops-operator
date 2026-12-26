package trigger

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/httpmux"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/contract"
)

// maxInboundBytes bounds a /signal/inbound body.
const maxInboundBytes = 1 << 20

// inboundShape is the refusal a body that is not `{"source","signals":[...]}`
// gets.
const inboundShape = `need {"source","signals":[...]}`

type inboundRequest struct {
	Source  string                      `json:"source"`
	Signals []contract.NormalizedSignal `json:"signals"`
}

// DecodeInbound is the HTTP binding of POST /signal/inbound: the body becomes
// the accept command, carrying the adapter the caller's token is scoped to.
// The route table (still the HTTP edge's) runs it through the shared command
// processor and encodes the result.
func DecodeInbound(r *http.Request) (contract.AcceptInbound, error) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, maxInboundBytes))
	var in inboundRequest
	if err := json.Unmarshal(body, &in); err != nil || in.Source == "" || len(in.Signals) == 0 {
		return contract.AcceptInbound{}, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: inboundShape}
	}
	return contract.AcceptInbound{Source: in.Source, Signals: in.Signals, ScopeAdapter: httpmux.ScopeFrom(r.Context())}, nil
}

// EncodeAccepted answers an accepted batch: `202 {"invocationId","taskIds"}`
// plus `queued` (= len(taskIds) — ACCEPTED, not stored) and `reason` whenever
// any signal was filtered. A fully filtered batch still replies 202, with
// empty taskIds and queued: 0.
func EncodeAccepted(w http.ResponseWriter, a contract.Accepted) {
	out := map[string]any{
		"invocationId": a.InvocationID,
		"taskIds":      a.TaskIDs,
		"queued":       len(a.TaskIDs),
	}
	if a.Filtered {
		out["reason"] = contract.ReasonFiltered
	}
	if len(a.TaskIDs) > 0 {
		w.Header().Set("Location", "/state/tasks/"+a.TaskIDs[0])
	}
	httptransport.WriteJSON(w, http.StatusAccepted, out)
}

// Ingest is the in.signal queue's consumer: a pool of workers claiming the
// lane and dispatching each task to the ingest handler. It runs on every
// replica the manager gives a runnable to, sized by the one knob every pool of
// this process resolves.
type Ingest struct {
	pool *consumer.Pool
}

// NewIngest builds the pool over a transport, dispatching each claimed task to
// dispatch — the ingest processor's own. A bad configuration is refused here,
// at setup, not when the pool starts.
func NewIngest(transport command.Transport, dispatch consumer.HandlerFunc) (*Ingest, error) {
	pool, err := consumer.New(consumer.Config{
		Transport: transport, Queue: command.QueueSignal, Handler: dispatch,
		Concurrency: consumer.ConcurrencyFromEnv(), HandlerTimeout: consumer.HandlerTimeoutFromEnv(),
	})
	if err != nil {
		return nil, fmt.Errorf("in.signal task consumer: %w", err)
	}
	return &Ingest{pool: pool}, nil
}

// Start runs the pool until ctx ends.
func (t *Ingest) Start(ctx context.Context) error { return t.pool.Run(ctx) }
