package handler

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/activity"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// POST /work/context — the context-sync sidecar reports one operation.
//
// It rides the WORK contract rather than the adapter contract, because the
// sidecar is part of a runtime pod: it is reached the same way, lives the same
// life, and authenticating it as an adapter would give a pod-local process an
// adapter's scope for no reason.
//
// The split between what is recorded WHERE is the same split the rest of the
// manager already makes:
//
//   - The STREAM of operations is declared-lossy telemetry, so it goes to the
//     activity log, which yields the console's per-conversation view and the
//     Prometheus registry from one instrumentation pass.
//   - The FACT of the latest successful checkpoint is durable state, because
//     whether a conversation has a usable context after a crash decides whether
//     it can continue at all — and that cannot depend on a ring buffer entry
//     that may have been evicted. It goes on the Conversation.

// contextKind maps the sidecar's vocabulary to activity kinds. A closed set:
// an unknown kind is refused rather than passed through, so a future sidecar
// cannot invent event kinds the metrics layer has never seen.
func contextKind(kind string) (string, bool) {
	switch kind {
	case "context.restore":
		return activity.KindContextRestored, true
	case "context.checkpoint":
		return activity.KindContextCheckpoint, true
	case "context.skip":
		return activity.KindContextSkipped, true
	case "context.failed":
		return activity.KindContextFailed, true
	}
	return "", false
}

// contextCode bounds the reason label. Anything else becomes empty rather than
// being forwarded, because Code is a metric label and an unbounded one grows
// series without limit.
func contextCode(reason string) string {
	switch reason {
	case activity.CodeContextWorkBoundary, activity.CodeContextInterval,
		activity.CodeContextShutdown, activity.CodeContextStart:
		return reason
	}
	return ""
}

func contextDetail(rep contract.ContextReport) string {
	if rep.Error != "" {
		return rep.Error
	}
	b, _ := json.Marshal(map[string]any{
		"bytes": rep.Bytes, "files": rep.Files, "quiesced": rep.Quiesced,
	})
	return string(b)
}

// contextData carries the same facts as the detail, structured. The detail
// stays as it was for the readers that parse it.
func contextData(rep contract.ContextReport) map[string]string {
	if rep.Error != "" {
		return nil
	}
	return map[string]string{
		"bytes":    strconv.FormatInt(rep.Bytes, 10),
		"files":    strconv.Itoa(rep.Files),
		"quiesced": strconv.FormatBool(rep.Quiesced),
	}
}

// recordCheckpoint stamps the durable half onto the Conversation.
func (s *Work) recordCheckpoint(ctx context.Context, rep contract.ContextReport) error {
	_, err := state.Mutate(ctx, s.Conversations, state.Key(rep.Conversation), func(c *state.ConversationRecord) error {
		c.ContextCheckpoint = &state.ContextCheckpoint{
			At:       time.Now().UTC(),
			Quiesced: rep.Quiesced,
			Bytes:    rep.Bytes,
		}
		// A best-effort copy is worth reporting on the conversation too: a reader
		// deciding whether continuity is safe needs to know the newest copy may
		// hold a torn file.
		if !rep.Quiesced {
			c.SetCondition(state.Condition{
				Type:    "ContextCheckpointQuiesced",
				Status:  state.ConditionFalse,
				Reason:  "TakenMidRun",
				Message: "the newest durable copy was taken while a run was inflight and may hold a partially written file",
			})
		}
		return nil
	})
	return state.IgnoreNotFound(err)
}
