package httpmux

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func echoBody(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	_, _ = w.Write([]byte("local:" + string(b)))
}

func TestLeaderProxyServesLocallyWhenLeaderOrExempt(t *testing.T) {
	asked := 0
	l := Leader{
		IsLeader: func(context.Context) bool { asked++; return false },
		Target:   func(context.Context) string { return "" },
	}
	mw := LeaderProxy(l, func(p string) bool { return p == "/healthz" })(http.HandlerFunc(echoBody))

	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, newReq(http.MethodPost, "/healthz", strings.NewReader("x")))
	if rec.Body.String() != "local:x" || asked != 0 {
		t.Fatalf("exempt path: body %q, lease asked %d times, want local and 0", rec.Body.String(), asked)
	}

	leader := Leader{IsLeader: func(context.Context) bool { return true }, Target: l.Target}
	rec = httptest.NewRecorder()
	LeaderProxy(leader, func(string) bool { return false })(http.HandlerFunc(echoBody)).
		ServeHTTP(rec, newReq(http.MethodPost, "/x", strings.NewReader("y")))
	if rec.Body.String() != "local:y" {
		t.Fatalf("leader: body %q, want local", rec.Body.String())
	}
}

func TestLeaderProxyForwardsToTheLeaderOnANonLeader(t *testing.T) {
	var got string
	leaderSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.URL.Path + ":" + string(b)
		_, _ = w.Write([]byte("remote"))
	}))
	defer leaderSrv.Close()
	l := Leader{
		IsLeader: func(context.Context) bool { return false },
		Target:   func(context.Context) string { return strings.TrimPrefix(leaderSrv.URL, "http://") },
	}
	rec := httptest.NewRecorder()
	LeaderProxy(l, func(string) bool { return false })(http.HandlerFunc(echoBody)).
		ServeHTTP(rec, newReq(http.MethodPost, "/work", strings.NewReader("body")))
	if rec.Body.String() != "remote" || got != "/work:body" {
		t.Fatalf("answer %q, leader saw %q, want the leader's answer with the body", rec.Body.String(), got)
	}
}

func TestLeaderProxyFallsThroughWithTheBodyWhenTheLeaderIsUnreachable(t *testing.T) {
	for name, target := range map[string]string{"unknown": "", "refused": "127.0.0.1:1"} {
		l := Leader{
			IsLeader: func(context.Context) bool { return false },
			Target:   func(context.Context) string { return target },
		}
		rec := httptest.NewRecorder()
		LeaderProxy(l, func(string) bool { return false })(http.HandlerFunc(echoBody)).
			ServeHTTP(rec, newReq(http.MethodPost, "/work", strings.NewReader("keep")))
		if rec.Body.String() != "local:keep" {
			t.Errorf("%s: body %q, want the local handler to still receive the body", name, rec.Body.String())
		}
	}
}
