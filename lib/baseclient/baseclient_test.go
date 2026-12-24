package baseclient

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestNewJSONRequest(t *testing.T) {
	req, err := NewJSONRequest(context.Background(), "POST", "http://x/p", []byte(`{}`), "tok")
	if err != nil {
		t.Fatal(err)
	}
	if req.Header.Get("Authorization") != "Bearer tok" || req.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("headers: %v", req.Header)
	}
	b, _ := io.ReadAll(req.Body)
	if string(b) != "{}" {
		t.Fatalf("body %q", b)
	}
	req, _ = NewJSONRequest(context.Background(), "GET", "http://x/p", nil, "tok")
	if req.Body != nil || req.Header.Get("Content-Type") != "" {
		t.Fatalf("bodyless GET carried body/content-type")
	}
	if _, err := NewJSONRequest(context.Background(), "BAD METHOD", "http://x", nil, ""); err == nil {
		t.Fatal("want error")
	}
}

func TestStatusErrorTruncatesAndTrims(t *testing.T) {
	err := StatusError("GET", "/p", 503, strings.NewReader("  nope \n"))
	if err.Error() != "GET /p: 503 nope" {
		t.Fatal(err)
	}
	err = StatusError("GET", "/p", 500, strings.NewReader(strings.Repeat("a", MaxErrorBody*2)))
	if want := len("GET /p: 500 ") + MaxErrorBody; len(err.Error()) != want {
		t.Fatalf("len %d want %d", len(err.Error()), want)
	}
}

func TestIsRefused(t *testing.T) {
	if IsRefused(399) || !IsRefused(400) || !IsRefused(http.StatusInternalServerError) {
		t.Fatal("boundary")
	}
}
