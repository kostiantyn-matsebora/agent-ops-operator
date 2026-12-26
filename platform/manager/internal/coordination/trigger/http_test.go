package trigger

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// erroringReader always fails to read, for exercising readJSON's error path —
// an httptest body backed by a string or bytes.Reader never errors, so this is
// the only way to reach it.
type erroringReader struct{}

func (erroringReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestReadJSONPropagatesAReadError(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/coordinate/invoke", erroringReader{})
	var v map[string]any
	if err := readJSON(req, &v); err == nil {
		t.Fatal("want an error when the body cannot be read")
	}
}
