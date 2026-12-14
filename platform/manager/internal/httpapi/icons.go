// GET /state/icons?ref= (entity-icons design D-11): the one door a browser
// ever reaches for a non-aops: icon reference's bytes — the manager fetches
// each such reference at most once (internal/iconsync), and every surface
// that drew that reference reads the SAME stored copy from here afterward.
// An aops: reference never reaches this handler: it resolves from the
// console's own bundled set, never from the state store.
//
// ref is a query parameter, not a path segment, because a URL reference
// carries its own "//" and net/http's ServeMux redirects a path it would
// otherwise clean before any pattern — {ref...} included — ever sees it.
package httpapi

import (
	"errors"
	"net/http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// handleStateIconGet serves a stored icon's bytes under its own
// Content-Type. A reference this manager has never fetched, or fetched and
// failed with no earlier good copy, answers 404 — the same "nothing to
// draw" a caller treats a missing aops: name as, never a hard failure.
func (s *Server) handleStateIconGet(w http.ResponseWriter, r *http.Request) {
	if !onlyParams(w, r, "ref") {
		return
	}
	ref := r.URL.Query().Get("ref")
	if ref == "" || s.Icons == nil {
		writeJSON(w, 404, map[string]string{"error": "icon not found"})
		return
	}
	icon, err := s.Icons.Get(r.Context(), state.Key(ref))
	if err != nil {
		code := 500
		if errors.Is(err, state.ErrNotFound) {
			code = 404
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", icon.ContentType)
	w.WriteHeader(200)
	_, _ = w.Write(icon.Data)
}
