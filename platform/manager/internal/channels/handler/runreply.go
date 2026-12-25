package handler

import (
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// RunReplyMessage builds what a completed run says on a bound thread, FROM THE
// RECORDED RUN ALONE. That is the point: `/work/done` and the reconciler
// backstop must compose the same message from the same facts, or a re-derived
// reply would differ from the one it replaces.
//
// A run that produced nothing is a FAILURE to report, not an answer to render —
// it goes out as a notice so an adapter styles it as one rather than presenting
// an empty agent reply.
func RunReplyMessage(run *state.Run) domain.Message {
	body := strings.TrimSpace(run.Result)
	switch {
	case run.Status != "succeeded" && body != "":
		// A FAILED run that said why. Its result is the explanation — "this
		// conversation cannot be continued", a refusal, a diagnosis — and
		// discarding it in favour of "run failed" is exactly the inarticulate
		// failure that made answering-without-context look like the lesser evil.
		// The reader gets the reason; the level still says something went wrong.
		// The body is the agent's own text and reaches the adapter as written —
		// an adapter parses it exactly as it parses an answer, because the
		// grammar follows the TEXT and not the message kind.
		return domain.Warn(body)
	case run.Status != "succeeded":
		return domain.Warn("❌ run failed (" + run.Status + ")")
	case body == "":
		return domain.Warn("❌ run finished without output")
	default:
		return domain.AnswerMessage(body, run.Status)
	}
}
