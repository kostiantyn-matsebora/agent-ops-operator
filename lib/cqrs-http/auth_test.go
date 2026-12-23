package httptransport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func reqWithAuth(h string) *http.Request {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
	if h != "" {
		r.Header.Set("Authorization", h)
	}
	return r
}

func TestBearerTokenReadsTheScheme(t *testing.T) {
	if got := BearerToken(reqWithAuth("Bearer abc")); got != "abc" {
		t.Fatalf("got %q, want abc", got)
	}
	if got := BearerToken(reqWithAuth("Basic abc")); got != "" {
		t.Fatalf("another scheme must read empty, got %q", got)
	}
	if got := BearerToken(reqWithAuth("")); got != "" {
		t.Fatalf("absent header must read empty, got %q", got)
	}
}

func TestValidBearerMatchesOnlyTheExactToken(t *testing.T) {
	if !ValidBearer(reqWithAuth("Bearer secret"), "secret") {
		t.Fatal("the exact token must match")
	}
	if ValidBearer(reqWithAuth("Bearer other"), "secret") {
		t.Fatal("a different token must not match")
	}
	if ValidBearer(reqWithAuth("Bearer secret"), "") {
		t.Fatal("an empty want admits nobody")
	}
	if ValidBearer(reqWithAuth(""), "secret") {
		t.Fatal("a request with no credential must not match")
	}
}
