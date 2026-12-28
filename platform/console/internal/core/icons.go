package core

import (
	"io"
	"net/http"
	"net/url"
)

// maxIconBytes bounds an icon relayed to the browser.
const maxIconBytes = 1 << 20

// IconProxy serves GET /api/icons?ref=, the console's own proxy to the manager's
// GET /state/icons?ref= (entity-icons design D-11). The browser never reaches the
// manager directly for this and never holds its token, the same reason every
// other manager read crosses the backend first. The reference travels in the
// query, never a path segment, so a URL reference's own "//" arrives whole.
func IconProxy(mgr *Manager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ref := r.URL.Query().Get("ref")
		if ref == "" {
			WriteError(w, http.StatusBadRequest, "missing ref")
			return
		}
		resp, err := mgr.Send(r.Context(), http.MethodGet, "/state/icons?ref="+url.QueryEscape(ref), nil)
		if err != nil {
			WriteError(w, http.StatusBadGateway, err.Error())
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= http.StatusBadRequest {
			WriteError(w, resp.StatusCode, "icon not found")
			return
		}
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, maxIconBytes))
	})
}
