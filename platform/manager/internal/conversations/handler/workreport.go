package handler

import (
	"context"
	"strconv"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// runtimeImageNode names the node a run's own calls leave from: the image the
// conversation's pod runs, resolved by the same rule the pod builder uses. A
// runtime that no longer resolves, or a deployment with no image anywhere,
// falls back to the AgentRuntime itself — a hop from a coarser node is honest,
// one from an image nobody ran is not.
func (s *Work) runtimeImageNode(ctx context.Context, conv *state.ConversationRecord) *activity.NodeRef {
	if backend, err := s.peers().Backend(ctx, conv.ID); err == nil && backend.Image != "" {
		return activity.Node(activity.NodeRuntimeImage, backend.Image)
	}
	return activity.Node(activity.NodeRuntime, s.runtimeName(ctx, conv))
}

// emitRunCalls records one model.call per turn and one tool.call per tool
// call. A report with neither emits nothing, and resolves nothing.
func (s *Work) emitRunCalls(ctx context.Context, conv *state.ConversationRecord,
	pipeline, runID string, d *contract.WorkDone) {

	if len(d.Turns) == 0 && len(d.ToolCalls) == 0 {
		return
	}
	from := s.runtimeImageNode(ctx, conv)
	for _, t := range d.Turns {
		e := activity.Event{
			Kind: activity.KindModelCall, From: from,
			Pipeline: pipeline, Conversation: conv.Name, RunID: runID,
			Detail: t.Model,
			Data: withCounts(map[string]string{fieldModel: t.Model, "stopReason": t.StopReason},
				map[string]*int64{"tokensIn": t.TokensIn, "tokensOut": t.TokensOut,
					"cacheReadTokens": t.CacheReadTokens, "cacheCreationTokens": t.CacheCreationTokens}),
		}
		if t.Model != "" {
			e.To = activity.Node(activity.NodeModel, t.Model)
		}
		s.Activity.Emit(e)
	}
	for _, c := range d.ToolCalls {
		e := activity.Event{
			Kind: activity.KindToolCall, From: from,
			Pipeline: pipeline, Conversation: conv.Name, RunID: runID,
			Detail: c.Tool,
			Data: withCounts(map[string]string{fieldTool: c.Tool, "server": c.Server},
				map[string]*int64{"resultBytes": c.ResultBytes}),
		}
		if c.Server != "" {
			e.To = activity.Node(activity.NodeMCPServer, c.Server)
		}
		if c.DurationMs != nil {
			e.LatencyMs = *c.DurationMs
		}
		s.Activity.Emit(e)
	}
}

// withCounts merges the present counts into the present strings, dropping
// every absent fact rather than writing it as empty or zero.
func withCounts(strs map[string]string, counts map[string]*int64) map[string]string {
	out := map[string]string{}
	for k, v := range strs {
		if v != "" {
			out[k] = v
		}
	}
	for k, v := range counts {
		if v != nil {
			out[k] = strconv.FormatInt(*v, 10)
		}
	}
	return out
}

// The activity data keys a run's model and tool calls travel under.
const (
	fieldModel = "model"
	fieldTool  = "tool"
)
