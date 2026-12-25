package httpapi

import (
	"net/http"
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
