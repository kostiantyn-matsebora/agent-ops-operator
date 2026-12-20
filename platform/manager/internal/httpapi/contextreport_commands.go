package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/activity"
)

func (s *Server) registerContextReportCommands() {
	_ = command.Register(s.Commands, func(rep contextReport) (struct{}, error) {
		kind, ok := contextKinds[rep.Kind]
		if !ok {
			return struct{}{}, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "unknown context event kind"}
		}
		if rep.Conversation == "" {
			return struct{}{}, &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "conversation is required"}
		}
		status := activity.StatusOK
		if rep.Error != "" {
			status = activity.StatusError
		}
		s.Activity.Emit(activity.Event{
			Kind:         kind,
			Status:       status,
			Conversation: rep.Conversation,
			From:         &activity.NodeRef{Kind: activity.NodeRuntime, Name: rep.Conversation},
			To:           &activity.NodeRef{Kind: activity.NodeConversation, Name: rep.Conversation},
			LatencyMs:    rep.DurationMs,
			Code:         contextCodes[rep.Reason],
			Detail:       contextDetail(rep),
			Data:         contextData(rep),
		})
		// ONLY a checkpoint that transferred data updates the CR; a skip writes
		// nothing. The checkpoint already succeeded on disk, so a patch failure
		// is logged through the response, never retried by the sidecar.
		if kind == activity.KindContextCheckpoint && rep.Error == "" {
			if err := s.recordCheckpoint(context.Background(), rep); err != nil {
				return struct{}{}, errors.New("recorded telemetry but failed to patch status: " + err.Error())
			}
		}
		return struct{}{}, nil
	})
}

// contextReportBinding keeps /work/context's own wire convention: text/plain
// http.Error refusals and a 204 on success, not the JSON envelope.
func (s *Server) contextReportBinding() http.HandlerFunc {
	s.ensureCommands()
	return func(w http.ResponseWriter, r *http.Request) {
		var rep contextReport
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&rep); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		_, err := command.SendWithContext[contextReport, struct{}](s.Commands, r.Context(), rep)
		if err != nil {
			if qe, ok := err.(*cqrs.Error); ok {
				http.Error(w, qe.Detail, httptransport.StatusFor(qe.Code))
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}