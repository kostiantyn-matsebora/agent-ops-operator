package httpapi

import (
	"context"
	"net/http"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// handleContextReset answered a channel's reset-context verb directly
// (reachConversation's binding check, removed with it). Resetting a
// conversation's context is a conversation command now (conversation-
// commands design D-a/D-b, handleCommandResetContext in command.go):
// channel-output-only design D-f retires this route for one manager
// release (410 naming the replacement), then 404.
func (s *Server) handleContextReset(w http.ResponseWriter, r *http.Request) {
	s.retiredChannelRoute(retiredReply{
		Error:       "retired in channel contract 4.0.0: resetting context is a command",
		Replacement: "POST /command/conversations/{name}/reset-context",
	})(w, r)
}

// announceContextReset posts a notice to each bound thread — called from
// taskResetContext (convtasks.go), after the patch it announces has
// actually landed.
//
// A TYPED message, never rendered text: the manager composes meaning and the
// adapter composes presentation, so no transport dialect appears here.
func (s *Server) announceContextReset(ctx context.Context, conv *state.ConversationRecord) {
	if s.Ops == nil {
		return
	}
	for _, ref := range conv.ChannelRefs {
		var ch agentopsv1alpha1.Channel
		key := types.NamespacedName{Namespace: s.Namespaces.Control, Name: ref}
		if err := s.Reader.Get(ctx, key, &ch); err != nil {
			continue // channel gone: nobody left to tell
		}
		s.Ops.EnqueueMessage(ctx, &ch, conv, conv.ThreadFor(ref), channelsdomain.Warn(
			"This conversation's stored context was reset by an operator. "+
				"Its previous memory is gone, and the next message starts fresh."))
	}
}
