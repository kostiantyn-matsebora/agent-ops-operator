package main

import (
	"io"
	"net/http"
	"net/url"
)

// handleIconProxy proxies GET /api/icons?ref= to the manager's own
// GET /state/icons?ref= (entity-icons design D-11). The browser never
// reaches the manager directly for this, and never holds its token — the
// same reason every other manager read crosses through this package first.
func (a *API) handleIconProxy(w http.ResponseWriter, r *http.Request) {
	ref := r.URL.Query().Get(paramRef)
	if ref == "" {
		writeJSON(w, 400, map[string]string{fieldError: "missing ref"})
		return
	}
	resp, err := a.mgr.Send(r.Context(), http.MethodGet, "/state/icons?ref="+url.QueryEscape(ref), nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{fieldError: err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		writeJSON(w, resp.StatusCode, map[string]string{fieldError: "icon not found"})
		return
	}
	w.Header().Set(headerContentType, resp.Header.Get(headerContentType))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, resp.Body)
}
