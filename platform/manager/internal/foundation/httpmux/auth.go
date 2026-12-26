package httpmux

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

const (
	fieldError          = "error"
	errAdapterAuthUnset = "adapter auth not configured"
	errCommandAuthUnset = "command auth not configured"
	errUnauthorized     = "unauthorized"
)

// Settings is what the wrappers check a request against. It is read on every
// request, never captured, so a credential the process changes after the mux
// is built is the one a request meets.
type Settings struct {
	// AdapterToken is the master adapter credential. Empty disables every
	// adapter-keyed surface (503): unconfigured is unauthorized.
	AdapterToken string
	// StateReadToken is the non-adapter reader's credential for /state/*.
	StateReadToken string
	// CommandToken is the /command/* credential, isolated from the others.
	CommandToken string
	// Client lists the adapter CRs a derived token is re-derived against.
	Client client.Client
	// Control is the namespace those CRs live in.
	Control string
}

// Auth builds the bearer-token wrappers. Settings is asked per request.
// ChannelToken and SignalToken derive an adapter's token from the master
// token and its name (HMAC, stateless, no Secret read): the derivation is the
// chat module's, so it is handed in rather than imported.
type Auth struct {
	Settings     func() Settings
	ChannelToken func(master, name string) string
	SignalToken  func(master, name string) string
}

// scopeKey carries the authenticated adapter's scope — its CR name, which IS
// the type key Channels/SignalSources select — through the request context
// ("" = master token, full scope).
type scopeKey struct{}

// WithScope returns ctx carrying an adapter scope. The wrappers set it on a
// derived token. Tests and a handler's own authentication use it too.
func WithScope(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, scopeKey{}, name)
}

// ScopeFrom is the authenticated adapter's name, "" for the master token.
func ScopeFrom(ctx context.Context) string {
	scope, _ := ctx.Value(scopeKey{}).(string)
	return scope
}

// tokenEquals is the constant-time comparison every wrapper makes.
func tokenEquals(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func refuse(w http.ResponseWriter, status int, msg string) {
	httptransport.WriteJSON(w, status, map[string]string{fieldError: msg})
}

// Adapter guards /channel/* (constant-time): the master token (ADAPTER_TOKEN
// env) has full scope; a per-adapter token — HMAC-derived from the master key
// and the ChannelAdapter name, validated by re-derivation against the adapter
// list (stateless, survives restarts, zero Secret reads) — is scoped to that
// adapter's name.
func (a Auth) Adapter(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := a.Settings()
		if s.AdapterToken == "" {
			refuse(w, 503, errAdapterAuthUnset)
			return
		}
		got := httptransport.BearerToken(r)
		if tokenEquals(got, s.AdapterToken) {
			next(w, r)
			return
		}
		if name, ok := a.channelScope(r.Context(), s, got); ok {
			next(w, r.WithContext(WithScope(r.Context(), name)))
			return
		}
		refuse(w, 401, errUnauthorized)
	}
}

// Signal guards /signal/* (constant-time): the master token has full scope; a
// per-SignalAdapter token — derived with the signal-specific context and
// validated by re-derivation against the SignalAdapter list (stateless, zero
// Secret reads) — is scoped to that adapter's name. ChannelAdapter tokens
// validate against no SignalAdapter and get 401 here.
func (a Auth) Signal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := a.Settings()
		if s.AdapterToken == "" {
			refuse(w, 503, errAdapterAuthUnset)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if tokenEquals(got, s.AdapterToken) {
			next(w, r)
			return
		}
		if name, ok := a.signalScope(r.Context(), s, got); ok {
			next(w, r.WithContext(WithScope(r.Context(), name)))
			return
		}
		refuse(w, 401, errUnauthorized)
	}
}

// Command guards /command/* (constant-time): ONE flat shared secret, distinct
// from the adapter, control-plane and state-read credentials
// (conversation-commands design D-a), so a caller holding any of the others
// reaches nothing here, and this one reaches nothing of theirs. Unlike
// Adapter there is no per-adapter derivation: reach is stated by the
// credential alone, the WHOLE install (design D-b).
func (a Auth) Command(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := a.Settings()
		if s.CommandToken == "" {
			refuse(w, 503, errCommandAuthUnset)
			return
		}
		got := httptransport.BearerToken(r)
		if tokenEquals(got, s.CommandToken) {
			next(w, r)
			return
		}
		refuse(w, 401, errUnauthorized)
	}
}

// State guards /state/* (design D-6, constant-time): the master token (full
// reach, same as Adapter's), STATE_READ_TOKEN (a non-adapter reader —
// housekeeping, scoped to this surface alone), or a derived
// ChannelAdapter/SignalAdapter token whose CR sets spec.stateAccess. It is
// deliberately NOT Adapter with an extra check bolted on: Adapter's
// master-token/derived-token halves grant every adapter the SAME reach, while
// here an adapter's own derived token must additionally be GRANTED by its CR,
// so the two cannot be folded into one without the grant becoming implicit
// everywhere Adapter is reused.
//
// 401 (token does not derive from anything) vs 403 (it derives, but the CR
// does not declare stateAccess) is the distinction design D-6 draws: a
// caller presenting an adapter's real identity is told exactly what field to
// set, where a caller presenting nothing recognisable is told nothing about
// what exists.
func (a Auth) State(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := a.Settings()
		if s.AdapterToken == "" {
			refuse(w, 503, errAdapterAuthUnset)
			return
		}
		got := httptransport.BearerToken(r)
		if tokenEquals(got, s.AdapterToken) {
			next(w, r)
			return
		}
		if s.StateReadToken != "" && tokenEquals(got, s.StateReadToken) {
			next(w, r)
			return
		}
		name, granted, found := a.stateAdapterFor(r.Context(), s, got)
		if !found {
			refuse(w, 401, errUnauthorized)
			return
		}
		if !granted {
			refuse(w, 403, fmt.Sprintf("adapter %q does not declare spec.stateAccess", name))
			return
		}
		next(w, r.WithContext(WithScope(r.Context(), name)))
	}
}

// stateAdapterFor finds the ChannelAdapter or SignalAdapter whose derived
// token is got. found is false when none derives it, granted reports whether
// that CR declares spec.stateAccess.
func (a Auth) stateAdapterFor(ctx context.Context, s Settings, got string) (name string, granted, found bool) {
	var channels agentopsv1alpha1.ChannelAdapterList
	if err := s.Client.List(ctx, &channels, client.InNamespace(s.Control)); err == nil {
		for i := range channels.Items {
			c := &channels.Items[i]
			if tokenEquals(got, a.ChannelToken(s.AdapterToken, c.Name)) {
				return c.Name, c.Spec.StateAccess, true
			}
		}
	}
	var sources agentopsv1alpha1.SignalAdapterList
	if err := s.Client.List(ctx, &sources, client.InNamespace(s.Control)); err == nil {
		for i := range sources.Items {
			sa := &sources.Items[i]
			if tokenEquals(got, a.SignalToken(s.AdapterToken, sa.Name)) {
				return sa.Name, sa.Spec.StateAccess, true
			}
		}
	}
	return "", false, false
}

// AnyAdapter accepts the master token or ANY derived adapter token, channel
// or signal. The introspection surfaces are cross-cutting — the console holds
// both identities and reads them with whichever it has — so scoping them to
// one adapter kind would only force a caller to pick a token arbitrarily.
func (a Auth) AnyAdapter(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := a.Settings()
		if s.AdapterToken == "" {
			refuse(w, 503, errAdapterAuthUnset)
			return
		}
		got := httptransport.BearerToken(r)
		if tokenEquals(got, s.AdapterToken) {
			next(w, r)
			return
		}
		name, ok := a.channelScope(r.Context(), s, got)
		if !ok {
			name, ok = a.signalScope(r.Context(), s, got)
		}
		if ok {
			next(w, r.WithContext(WithScope(r.Context(), name)))
			return
		}
		refuse(w, 401, errUnauthorized)
	}
}

// channelScope finds the ChannelAdapter whose derived token is got. An
// unreadable list matches nothing, so the caller refuses.
func (a Auth) channelScope(ctx context.Context, s Settings, got string) (string, bool) {
	var adapters agentopsv1alpha1.ChannelAdapterList
	if err := s.Client.List(ctx, &adapters, client.InNamespace(s.Control)); err != nil {
		return "", false
	}
	for i := range adapters.Items {
		if tokenEquals(got, a.ChannelToken(s.AdapterToken, adapters.Items[i].Name)) {
			return adapters.Items[i].Name, true
		}
	}
	return "", false
}

// signalScope is channelScope for the SignalAdapter list.
func (a Auth) signalScope(ctx context.Context, s Settings, got string) (string, bool) {
	var adapters agentopsv1alpha1.SignalAdapterList
	if err := s.Client.List(ctx, &adapters, client.InNamespace(s.Control)); err != nil {
		return "", false
	}
	for i := range adapters.Items {
		if tokenEquals(got, a.SignalToken(s.AdapterToken, adapters.Items[i].Name)) {
			return adapters.Items[i].Name, true
		}
	}
	return "", false
}
