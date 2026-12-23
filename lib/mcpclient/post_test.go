package mcpclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPostReturnsAManagerErrorOnANon2xxStatus(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"out of scope"}`))
	}))
	defer ts.Close()
	c := New(ts.URL, "manager")

	err := c.Post(context.Background(), "/coordinate/invoke", "tok", map[string]any{}, nil)
	var me *Error
	if !errors.As(err, &me) {
		t.Fatalf("want a *Error, got %T: %v", err, err)
	}
	if me.Status != http.StatusForbidden {
		t.Fatalf("want status 403, got %d", me.Status)
	}
}

func TestPostDecodesA2xxBodyIntoOut(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"member":"m-1","status":"created"}`))
	}))
	defer ts.Close()
	c := New(ts.URL, "manager")

	var out map[string]string
	if err := c.Post(context.Background(), "/coordinate/invoke", "tok", map[string]any{}, &out); err != nil {
		t.Fatal(err)
	}
	if out["member"] != "m-1" || out["status"] != "created" {
		t.Fatalf("got %+v", out)
	}
}
