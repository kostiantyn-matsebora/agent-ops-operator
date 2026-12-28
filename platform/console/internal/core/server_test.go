package core

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testConfig() *Config {
	return &Config{UIToken: "secret", AuthEnabled: true, WriteEnabled: true}
}

func newTestServer(t *testing.T) *Server {
	t.Helper()
	return NewServer(testConfig(), func() string { return "c1" })
}

func do(h http.Handler, method, path string, mut func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, http.NoBody)
	if mut != nil {
		mut(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func bearer(req *http.Request) { req.Header.Set("Authorization", "Bearer secret") }
func asAlice(req *http.Request) {
	bearer(req)
	req.Header.Set("X-Forwarded-Email", "alice@example.test")
}

func TestHealthzNeedsNoAuth(t *testing.T) {
	rec := do(newTestServer(t).Handler(), "GET", "/healthz", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz = %d", rec.Code)
	}
}

func TestModulesListsOnlyRegisteredAndNamesDisabled(t *testing.T) {
	s := newTestServer(t)
	hello := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("hi")) })
	if err := s.Registry.Register(Entry{ID: "queues", Version: "1.0.0", SDK: "^1.0.0", Permissions: []string{"read"},
		Routes: []Route{{Pattern: "GET /api/queues/", Handler: hello, Permission: PermissionRead}}}); err != nil {
		t.Fatal(err)
	}
	s.Registry.MarkDisabled("topology")
	h := s.Handler()

	rec := do(h, "GET", "/api/modules", bearer)
	var list ModuleList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	if list.SDK != SDKVersion || len(list.Modules) != 1 || list.Modules[0].ID != "queues" {
		t.Fatalf("list = %+v, want only queues", list)
	}
	if routed := do(h, "GET", "/api/queues/x", bearer); routed.Code != http.StatusOK {
		t.Fatalf("registered module route = %d", routed.Code)
	}
	rec = do(h, "GET", "/api/topology/graph", bearer)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), ErrorModuleDisabled) || !strings.Contains(rec.Body.String(), "topology") {
		t.Fatalf("disabled module answered %d %q, want 404 module_disabled naming it", rec.Code, rec.Body.String())
	}
	if rec := do(h, "GET", "/api/modules", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list = %d, want 401", rec.Code)
	}
}

func TestRegisterRefusesARouteOutsideThePrefix(t *testing.T) {
	r := NewRegistry(NewGate(NewSettings(testConfig())))
	h := http.NotFoundHandler()
	for name, e := range map[string]Entry{
		"outside prefix": {ID: "queues", Routes: []Route{{Pattern: "GET /api/config/x", Handler: h, Permission: PermissionRead}}},
		"bad permission": {ID: "queues", Routes: []Route{{Pattern: "GET /api/queues/x", Handler: h, Permission: "admin"}}},
		"no handler":     {ID: "queues", Routes: []Route{{Pattern: "GET /api/queues/x", Permission: PermissionRead}}},
		"bad id":         {ID: "Queues"},
	} {
		if err := r.Register(e); err == nil {
			t.Errorf("%s: registered", name)
		}
	}
	if err := r.Register(Entry{ID: "queues"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(Entry{ID: "queues"}); err == nil {
		t.Error("a second registration of one id was accepted")
	}
}

func TestWriteRouteNeedsWritesAndAnIdentity(t *testing.T) {
	cfg := testConfig()
	s := NewServer(cfg, nil)
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if err := s.Registry.Register(Entry{ID: "conversations", Routes: []Route{{Pattern: "POST /api/conversations/x", Handler: ok, Permission: PermissionWrite}}}); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	// the shared token alone proves a session and the identity is "token": allowed
	if rec := do(h, "POST", "/api/conversations/x", bearer); rec.Code != http.StatusNoContent {
		t.Fatalf("token write = %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/conversations/x", asAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("forwarded-identity write = %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/conversations/x", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous write = %d, want 401", rec.Code)
	}
	off := false
	s.Settings.Adopt(ChannelConfig{WriteEnabled: &off})
	rec := do(h, "POST", "/api/conversations/x", asAlice)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), PermissionWrite) {
		t.Fatalf("write on a read-only console = %d %q, want 403 naming write", rec.Code, rec.Body.String())
	}
}

func TestExternalAuthWithNoForwardedIdentityRefusesWrites(t *testing.T) {
	cfg := &Config{AuthEnabled: false, ExternalAuthenticator: "oauth2-proxy", WriteEnabled: true}
	s := NewServer(cfg, nil)
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	_ = s.Registry.Register(Entry{ID: "conversations", Routes: []Route{
		{Pattern: "GET /api/conversations/r", Handler: ok, Permission: PermissionRead},
		{Pattern: "POST /api/conversations/w", Handler: ok, Permission: PermissionWrite},
	}})
	h := s.Handler()
	if rec := do(h, "GET", "/api/conversations/r", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("read through the external authenticator = %d", rec.Code)
	}
	if rec := do(h, "POST", "/api/conversations/w", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("unattributable write = %d, want 403", rec.Code)
	}
	rec := do(h, "POST", "/api/conversations/w", func(r *http.Request) { r.Header.Set("X-Auth-Request-User", "bob") })
	if rec.Code != http.StatusNoContent {
		t.Fatalf("attributed write = %d", rec.Code)
	}
}

func TestUnconfiguredTokenAuthorizesNobody(t *testing.T) {
	s := NewServer(&Config{AuthEnabled: true, WriteEnabled: true}, nil)
	h := s.Handler()
	if rec := do(h, "GET", "/api/modules", bearer); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no configured token admitted a bearer: %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/modules", func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") }); rec.Code != http.StatusUnauthorized {
		t.Fatalf("empty bearer admitted: %d", rec.Code)
	}
}

func TestLoginMintsASessionCookieAndSessionReportsIt(t *testing.T) {
	s := newTestServer(t)
	s.Gate.AddSessionFact(func(_ *http.Request, identity string) map[string]any {
		return map[string]any{"canCommand": identity != ""}
	})
	h := s.Handler()

	bad := httptest.NewRecorder()
	h.ServeHTTP(bad, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/login", strings.NewReader(`{"token":"nope"}`)))
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d", bad.Code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/login", strings.NewReader(`{"token":"secret"}`)))
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("login = %d cookies=%v", rec.Code, rec.Result().Cookies())
	}
	cookie := rec.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie flags: %+v", cookie)
	}
	rec = do(h, "GET", "/api/session", func(r *http.Request) { r.AddCookie(cookie) })
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["authenticated"] != true || body["identity"] != IdentityToken || body["canCommand"] != true || body["canWrite"] != true {
		t.Fatalf("session = %v", body)
	}
	do(h, "POST", "/api/logout", func(r *http.Request) { r.AddCookie(cookie) })
	rec = do(h, "GET", "/api/modules", func(r *http.Request) { r.AddCookie(cookie) })
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("a dropped session still admitted: %d", rec.Code)
	}
}

func TestStreamResyncsThenCarriesEveryFeed(t *testing.T) {
	s := newTestServer(t)
	feed := make(chan string, 1)
	feed <- "hello"
	s.Stream.Add(SubscribedFeed("note", func() (<-chan string, func()) { return feed, func() {} },
		func(_ *http.Request, v string) any { return map[string]string{"text": v} }))
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/stream", http.NoBody)
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	if resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatal("the stream may be buffered by a proxy")
	}
	var events []string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() && len(events) < 4 {
		if line := sc.Text(); strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "data:") {
			events = append(events, line)
		}
	}
	got := strings.Join(events, "|")
	if !strings.HasPrefix(got, `event: resync|data: {"cursor":"c1","reason":"connected"}|event: note|data: {"text":"hello"}`) {
		t.Fatalf("stream = %q", got)
	}
}

func TestStreamRequiresAuthentication(t *testing.T) {
	if rec := do(newTestServer(t).Handler(), "GET", "/api/stream", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous stream = %d", rec.Code)
	}
}

func TestProjectedCredentialFindsTheChannelsKey(t *testing.T) {
	t.Setenv("AGENTOPS_CRED_CONSOLE_commandToken", "cmd")
	t.Setenv("AGENTOPS_CRED_CONSOLE_uiToken", "ui")
	if got := ProjectedCredential(CredentialCommandToken); got != "cmd" {
		t.Fatalf("commandToken = %q", got)
	}
	if got := ProjectedCredential("absent"); got != "" {
		t.Fatalf("absent key = %q", got)
	}
}

func TestModuleEnabledDefaultsOnAndOnlyAnExplicitFalseDisables(t *testing.T) {
	s := NewSettings(testConfig())
	cfg, err := ParseChannelConfig(json.RawMessage(`{"modules":{"topology":{"enabled":false},"queues":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	s.Adopt(cfg)
	if s.ModuleEnabled("topology") || !s.ModuleEnabled("queues") || !s.ModuleEnabled("overview") {
		t.Fatal("only an explicit enabled:false may disable a module")
	}
	if _, err := ParseChannelConfig(json.RawMessage(`{`)); err == nil {
		t.Fatal("malformed config accepted")
	}
}
