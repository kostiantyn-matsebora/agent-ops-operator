// Package trigger is the conversations module's HTTP door. The command routes
// here take the actor from the identity the core's gate resolved and from
// nothing the request body says: a client never names who it is acting as.
package trigger

import (
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// PathName is the path wildcard naming the conversation.
const PathName = "name"

// Action returns the handler for one single-conversation action. The route is
// expected to carry a {name} wildcard.
func Action(c contract.Commander, action string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := c.Act(r.Context(), action, r.PathValue(PathName), core.Identity(r))
		if err != nil {
			writeCommandError(w, err)
			return
		}
		core.WriteJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
	})
}

// writeCommandError answers the typed refusals with their status. Anything else
// is the manager's own refusal or a failure on the way, reported as a bad
// gateway so the browser can tell it from a refusal made here.
func writeCommandError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, contract.ErrNoActor):
		core.WriteError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, contract.ErrNoCommandCredential):
		core.WriteError(w, http.StatusServiceUnavailable, "commands are unavailable: "+err.Error())
	case errors.Is(err, contract.ErrUnknownAction):
		core.WriteError(w, http.StatusNotFound, err.Error())
	default:
		core.WriteError(w, http.StatusBadGateway, err.Error())
	}
}
