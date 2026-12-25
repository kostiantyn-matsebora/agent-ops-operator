package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
)

func (s *Server) registerContextReportCommands() {
	_ = command.Register(s.Commands, s.recordContextReport)
}

func (s *Server) recordContextReport(rep contextReport) (struct{}, error) {
	kind, err := validateContextReport(rep)
	if err != nil {
		return struct{}{}, err
	}
	s.Activity.Emit(contextEvent(kind, rep))
	// ONLY a checkpoint that transferred data updates the CR; a skip writes
	// nothing. The checkpoint already succeeded on disk, so a patch failure
	// is logged through the response, never retried by the sidecar.
	if kind == activity.KindContextCheckpoint && rep.Error == "" {
		if err := s.recordCheckpoint(context.Background(), rep); err != nil {
			return struct{}{}, errors.New("recorded telemetry but failed to patch status: " + err.Error())
		}
	}
	return struct{}{}, nil
}

// validateContextReport resolves the report's activity kind, refusing an
// unknown kind or a report naming no conversation.
func validateContextReport(rep contextReport) (string, error) {
	kind, ok := contextKinds[rep.Kind]
	if !ok {
		return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "unknown context event kind"}
	}
	if rep.Conversation == "" {
		return "", &cqrs.Error{Code: cqrs.CodeInvalidCommand, Detail: "conversation is required"}
	}
	return kind, nil
}

// contextEvent renders the sidecar's report as the runtime-to-conversation
// activity event.
func contextEvent(kind string, rep contextReport) activity.Event {
	status := activity.StatusOK
	if rep.Error != "" {
		status = activity.StatusError
	}
	return activity.Event{
		Kind:         kind,
		Status:       status,
		Conversation: rep.Conversation,
		From:         &activity.NodeRef{Kind: activity.NodeRuntime, Name: rep.Conversation},
		To:           &activity.NodeRef{Kind: activity.NodeConversation, Name: rep.Conversation},
		LatencyMs:    rep.DurationMs,
		Code:         contextCodes[rep.Reason],
		Detail:       contextDetail(rep),
		Data:         contextData(rep),
	}
}

// contextReportBinding keeps /work/context's own wire convention: text/plain
// http.Error refusals and a 204 on success, not the JSON envelope.
func (s *Server) handleContextReport(w http.ResponseWriter, r *http.Request) {
	var rep contextReport
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxContextReportBytes)).Decode(&rep); err != nil {
		http.Error(w, errBadJSONPlain, http.StatusBadRequest)
		return
	}
	_, err := command.SendWithContext[contextReport, struct{}](s.Commands, r.Context(), rep)
	if err != nil {
		var qe *cqrs.Error
		if errors.As(err, &qe) {
			http.Error(w, qe.Detail, httptransport.StatusFor(qe.Code))
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
