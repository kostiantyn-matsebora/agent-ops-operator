package handler

import (
	"context"
	"encoding/json"

	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/tracehub"
)

// PostTrace serves POST /work/trace: it resolves the conversation the batch
// names — 404 when none does, exactly as /work/done resolves its own convo
// — then hands the trace hub only the events that belong to that
// conversation's CURRENT INFLIGHT run (API-15, design D6: the same trust
// /work/done already extends a runtime pod's own convo/runId). Anything
// else is discarded silently: not an error, not forwarded, and — per design
// D3 — never named in a log line.
func (s *Work) PostTrace(ctx context.Context, b contract.TraceBatch) (contract.TraceAccepted, error) {
	conv, err := s.workDoneConversation(ctx, b.Events[0].Convo)
	if err != nil {
		return contract.TraceAccepted{}, err
	}
	s.forwardTrace(ctx, &conv, b.Events)
	return contract.TraceAccepted{}, nil
}

// forwardTrace publishes every event of events that names conv's own id and
// its current inflight run. A conv with no inflight run at all — the batch
// arrived for a run that already finished — forwards nothing, by
// construction: every event then fails the RunID comparison below.
func (s *Work) forwardTrace(ctx context.Context, conv *state.ConversationRecord, events []contract.TraceEvent) {
	if s.Trace == nil || conv.Inflight == nil {
		return
	}
	runID := conv.Inflight.RunID
	for i := range events {
		e := events[i]
		if e.Convo != conv.ID || e.RunID != runID {
			continue
		}
		data, err := json.Marshal(e)
		if err != nil {
			// Never reached by a value this type can hold (every field is a
			// plain string, int or *bool); logged with no event content,
			// per design D3's "no log line with content".
			log.FromContext(ctx).Error(err, "marshal a trace event", "conversation", conv.Name)
			continue
		}
		s.Trace.Publish(ctx, tracehub.Event{Conversation: conv.ID, Data: data})
	}
}
