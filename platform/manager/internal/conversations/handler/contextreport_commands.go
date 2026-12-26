package handler

import (
	"context"
	"errors"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
)

func (s *Work) recordContextReport(rep contract.ContextReport) (struct{}, error) {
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
func validateContextReport(rep contract.ContextReport) (string, error) {
	kind, ok := contextKind(rep.Kind)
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
func contextEvent(kind string, rep contract.ContextReport) activity.Event {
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
		Code:         contextCode(rep.Reason),
		Detail:       contextDetail(rep),
		Data:         contextData(rep),
	}
}
