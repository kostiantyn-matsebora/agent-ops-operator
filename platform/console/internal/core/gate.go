package core

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The BFF core's authentication, sized to what the console can DO: it can
// instruct an agent that, in this install, may hold wide cluster rights. Three
// properties follow, each kept here rather than in a document because each is
// easy to erode:
//
//   - AN UNCONFIGURED TOKEN AUTHORIZES NOBODY, and is indistinguishable from a
//     wrong one. The one exception is an explicit declaration that something
//     else authenticates (Settings.AuthIsExternal), which takes two deliberate
//     statements neither of which can be arrived at by omission.
//   - WRITES NEED AN IDENTITY, not just a session. A trusted forward-auth header
//     supplies one; otherwise it is "token", honest about what was proven. Under
//     external authentication a write with no forward-auth identity is REFUSED.
//   - EVERY WRITE IS LOGGED with that identity.

const (
	sessionCookie = "agentops_console"
	sessionTTL    = 12 * time.Hour
	loginBodyMax  = 4 << 10

	// IdentityToken is the identity recorded when only the shared browser token
	// was proven and no proxy named a person.
	IdentityToken = "token"
)

// Permissions a module route may require (console-modules).
const (
	PermissionRead  = "read"
	PermissionWrite = "write"
)

// forwardAuthHeaders are the identity headers a fronting proxy sets, in
// preference order. They are trusted ONLY because reaching this port at all
// requires being inside the cluster or past that proxy: the console backend
// admits only the frontend.
var forwardAuthHeaders = []string{ //nolint:gochecknoglobals // read-only header inventory
	"X-Forwarded-Preferred-Username",
	"X-Forwarded-Email",
	"X-Forwarded-User",
	"X-Auth-Request-Preferred-Username",
	"X-Auth-Request-Email",
	"X-Auth-Request-User",
}

type identityKey struct{}

// Identity returns the authenticated writer for a request, or "" when none
// could be resolved. The value is DECIDED BY THE GATE, never reconstructed by a
// caller: "token" is legitimate only where a token was actually proven.
func Identity(r *http.Request) string {
	v, _ := r.Context().Value(identityKey{}).(string)
	return v
}

// WithIdentity returns a request whose Identity is id. The gate uses it; a test
// of a component that reads the identity uses it to stand in for the gate.
func WithIdentity(r *http.Request, id string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), identityKey{}, id))
}

// ForwardedIdentity reads a trusted forward-auth identity, or "" when none is
// present. It never invents one.
func ForwardedIdentity(r *http.Request) string {
	for _, h := range forwardAuthHeaders {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return v
		}
	}
	return ""
}

// Sessions holds browser sessions minted from the shared token.
type Sessions struct {
	mu   sync.Mutex
	byID map[string]time.Time
}

// NewSessions builds an empty session store.
func NewSessions() *Sessions { return &Sessions{byID: map[string]time.Time{}} }

// Valid reports whether id names a live session, dropping it when expired.
func (s *Sessions) Valid(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.byID[id]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(s.byID, id)
		return false
	}
	return true
}

// Mint opens a session and returns its id.
func (s *Sessions) Mint() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("mint session id: %w", err)
	}
	id := hex.EncodeToString(buf)
	s.mu.Lock()
	s.byID[id] = time.Now().Add(sessionTTL)
	for sid, exp := range s.byID { // opportunistic expiry sweep
		if time.Now().After(exp) {
			delete(s.byID, sid)
		}
	}
	s.mu.Unlock()
	return id, nil
}

// Drop ends a session.
func (s *Sessions) Drop(id string) {
	s.mu.Lock()
	delete(s.byID, id)
	s.mu.Unlock()
}

// SessionFact adds module- or install-specific fields to the session answer,
// so the shell learns what to offer without the core knowing what a module is.
// identity is the resolved writer, "" when none.
type SessionFact func(r *http.Request, identity string) map[string]any

// Gate is the BFF core's admission decision and the three endpoints that
// belong to it: login, logout and session.
type Gate struct {
	settings *Settings
	sessions *Sessions

	mu    sync.RWMutex
	facts []SessionFact
}

// NewGate builds the gate over the resolved settings.
func NewGate(settings *Settings) *Gate {
	return &Gate{settings: settings, sessions: NewSessions()}
}

// AddSessionFact registers a contributor to GET /api/session.
func (g *Gate) AddSessionFact(f SessionFact) {
	g.mu.Lock()
	g.facts = append(g.facts, f)
	g.mu.Unlock()
}

// Admit is THE authentication decision: was this request authenticated BY US,
// or did the release declare that someone else authenticated it? It returns the
// identity to record with the verdict, because who you are depends on which.
func (g *Gate) Admit(r *http.Request) (identity string, ok bool) {
	if g.settings.AuthIsExternal() {
		return ForwardedIdentity(r), true
	}
	want := g.settings.Token()
	if want == "" {
		return "", false
	}
	if c, err := r.Cookie(sessionCookie); err == nil && g.sessions.Valid(c.Value) {
		return identityOrToken(r), true
	}
	got := strings.TrimPrefix(r.Header.Get(headerAuthorization), bearerPrefix)
	if got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
		return identityOrToken(r), true
	}
	return "", false
}

func identityOrToken(r *http.Request) string {
	if id := ForwardedIdentity(r); id != "" {
		return id
	}
	return IdentityToken
}

// Read guards a READ route: authentication, and the resolved identity on the
// request context.
func (g *Gate) Read(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, ok := g.Admit(r)
		if !ok {
			WriteError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		next.ServeHTTP(w, WithIdentity(r, identity))
	})
}

// Write guards a WRITE route: authentication, the install-wide write gate and
// an identity to record the write against. The three refusals are reported
// apart because they need different fixes.
func (g *Gate) Write(action string, next http.Handler) http.Handler {
	return g.Read(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.settings.WritesAllowed() {
			WriteError(w, http.StatusForbidden, "this console is read-only (console.write.enabled=false); permission "+PermissionWrite+" is not granted")
			return
		}
		if !g.RequireIdentity(w, r) {
			return
		}
		// %q, not %s: the identity and path are client-supplied and may carry control
		// characters.
		//nolint:gosec // both client values are quoted
		log.Printf("console write: action=%s identity=%q path=%q", action, Identity(r), r.URL.Path)
		next.ServeHTTP(w, r)
	}))
}

// RequireIdentity refuses the request with 403, and writes that refusal, when
// no identity resolved; it returns false then.
func (g *Gate) RequireIdentity(w http.ResponseWriter, r *http.Request) bool {
	if Identity(r) != "" {
		return true
	}
	WriteError(w, http.StatusForbidden, "writes need an identity: this console authenticates nobody itself ("+
		g.settings.ExternalAuthenticatorName()+" does) and the request carries no forward-auth "+
		"identity header, so there is nothing to record this write against. "+
		"Configure the proxy to forward one (X-Forwarded-Email or X-Auth-Request-User).")
	return false
}

// Allows reports whether the request holds the permission: read needs a
// verdict of admitted, write additionally needs writes enabled and an identity.
func (g *Gate) Allows(r *http.Request, permission string) bool {
	identity, ok := g.Admit(r)
	switch permission {
	case PermissionRead:
		return ok
	case PermissionWrite:
		return ok && g.settings.WritesAllowed() && identity != ""
	}
	return false
}

func secureCookie(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get(headerForwardedProto), "https")
}

// newSessionCookie is the one place the cookie's flags are set, for the live
// cookie login mints and the cleared one logout sends.
func newSessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	//nolint:gosec // Secure follows the request's own TLS state (secureCookie), never a literal: a literal true breaks login over a plain internal hop
	return &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/", HttpOnly: true, Secure: secureCookie(r),
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge,
	}
}

// Login handles POST /api/login.
func (g *Gate) Login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, loginBodyMax)).Decode(&in); err != nil {
		WriteError(w, http.StatusBadRequest, `need {"token":"…"}`)
		return
	}
	want := g.settings.Token()
	if want == "" || subtle.ConstantTimeCompare([]byte(in.Token), []byte(want)) != 1 {
		// same answer either way: an unconfigured console must not be
		// distinguishable from a wrong password
		WriteError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	id, err := g.sessions.Mint()
	if err != nil {
		WriteError(w, http.StatusInternalServerError, "session")
		return
	}
	http.SetCookie(w, newSessionCookie(r, id, int(sessionTTL/time.Second)))
	WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Logout handles POST /api/logout.
func (g *Gate) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		g.sessions.Drop(c.Value)
	}
	http.SetCookie(w, newSessionCookie(r, "", -1))
	w.WriteHeader(http.StatusNoContent)
}

// Session handles GET /api/session: it lets the shell choose between the login
// form and the app without provoking a 401 on every load, and says which write
// affordances to render at all. Hiding a button the server would refuse is
// presentation; the server refuses regardless.
func (g *Gate) Session(w http.ResponseWriter, r *http.Request) {
	identity, ok := g.Admit(r)
	mode, source := "token", ""
	if g.settings.AuthIsExternal() {
		mode = "external"
	}
	switch identity {
	case "":
	case IdentityToken:
		source = "token"
	default:
		source = "forward-auth"
	}
	writes := g.settings.WritesAllowed()
	body := map[string]any{
		"authenticated":         ok,
		"configured":            g.settings.Token() != "",
		"identity":              identity,
		"identitySource":        source,
		"authMode":              mode,
		"externalAuthenticator": g.settings.ExternalAuthenticatorName(),
		"writeEnabled":          writes,
		"canWrite":              writes && identity != "",
	}
	if theme := strings.TrimSpace(g.settings.Channel().DefaultTheme); theme != "" {
		body["defaultTheme"] = theme
	}
	g.mu.RLock()
	facts := append([]SessionFact(nil), g.facts...)
	g.mu.RUnlock()
	for _, f := range facts {
		for k, v := range f(r, identity) {
			body[k] = v
		}
	}
	WriteJSON(w, http.StatusOK, body)
}
