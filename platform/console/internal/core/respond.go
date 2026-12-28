package core

import (
	"encoding/json"
	"net/http"
)

// WriteJSON writes v as the response body with the given status. Every
// component answers through it, so a content type is never forgotten and an
// encoding failure is never half-written after the header.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		status, body = http.StatusInternalServerError, []byte(`{"error":"encode response"}`)
	}
	w.Header().Set(headerContentType, mimeJSON)
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

// WriteError writes the console's one error body, {"error": message}.
func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, map[string]string{fieldError: message})
}
