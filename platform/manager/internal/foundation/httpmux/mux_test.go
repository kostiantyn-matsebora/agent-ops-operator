package httpmux

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandlerRegistersThenWrapsTheWholeMux(t *testing.T) {
	var order []string
	h := Handler(func(mux *http.ServeMux) {
		order = append(order, "register")
		mux.HandleFunc("GET /ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	}, func(next http.Handler) http.Handler {
		order = append(order, "wrap")
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Wrapped", "yes")
			next.ServeHTTP(w, r)
		})
	})
	if len(order) != 2 || order[0] != "register" || order[1] != "wrap" {
		t.Fatalf("order = %v, want register then wrap", order)
	}
	for path, want := range map[string]int{"/ping": http.StatusNoContent, "/nope": http.StatusNotFound} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, newReq(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
		if rec.Header().Get("X-Wrapped") != "yes" {
			t.Errorf("%s did not pass through the middleware: the wrap sees the mux's own 404 too", path)
		}
	}
}

// newReq builds a request with a context, as noctx wants of every test.
func newReq(method, target string, body io.Reader) *http.Request {
	return httptest.NewRequestWithContext(context.Background(), method, target, body)
}
