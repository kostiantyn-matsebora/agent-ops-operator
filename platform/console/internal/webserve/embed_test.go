//go:build embedui

package webserve

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The production build tag's UIHandler must serve the real embedded dist —
// this is the top-level entry point main() wires the whole server through,
// and it was entirely untested. Verified by asking for the SPA's own root,
// which every real deployment does on first load.
func TestUIHandlerServesEmbeddedIndex(t *testing.T) {
	rec := httptest.NewRecorder()
	UIHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("the embedded index.html must not be empty")
	}
}
