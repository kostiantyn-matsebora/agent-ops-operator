package httpapi

import (
	"fmt"
	"net/http"
	"strings"

	channelsmod "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/httpmux"
)

// leaderProxyMiddleware is the ONE place every route becomes a dumb proxy on
// a non-leader (hardcode-manager-replicas, generalized from the single
// /channel/ops exception chat-ops-broker-telegram-gateway shipped first).
//
// Every endpoint here ultimately reads or writes the Kubernetes API, which is
// consistent regardless of which replica answers — so in principle any
// replica could serve any of them correctly. In practice, repeatedly fixing
// ONE more endpoint at a time (first /channel/ops, then /activity*) was
// exactly the whack-a-mole this exists to stop: a replica this request
// happens to land on is an implementation detail no caller should have to
// route around, and the next endpoint nobody thought to check is the one
// that breaks next.
//
// /healthz is the one exemption answering about THIS pod specifically — it
// answers liveness/readiness for THIS pod, and proxying it would report on a
// different pod's health entirely. /state/ joins it (design D-7): a store
// read is backend-consistent, not leader-affine — Get/List/Watch answer the
// same from any replica, so proxying would only drop the console's and
// housekeeping's feeds during a leader rollout for no correctness gain. This
// already covers /state/tasks* and /state/dead-letters (async-command-bus
// task 5.8), since both are registered under the /state/ prefix.
//
// /channel/ops and /channel/ops/{id}/done join them too (async-command-bus
// design D-11): OpQueue is now bus-backed (sections 5/6), not an in-memory
// structure only the leader ever populated, so a claim/poll/complete reads
// or writes the bus consistently from any replica. The leader-only
// restriction that used to keep these two off this list was a property of
// the old in-memory queue, not of the endpoint itself, and is retired along
// with it.
//
// A handler reached despite this (the proxy attempt failed, or none applied)
// falls through to its OWN local behavior unchanged — ordinary,
// replica-safe handling that needed no leader at all.
func (s *Server) leaderProxyMiddleware() httpmux.Middleware {
	return httpmux.LeaderProxy(httpmux.Leader{IsLeader: s.isLeader, Target: s.leaderProxyTarget}, leaderExempt)
}

// leaderExempt names the paths that answer from ANY replica (see
// leaderProxyMiddleware's comment for why each is on the list).
func leaderExempt(path string) bool {
	return path == "/healthz" ||
		path == "/channel/ops" ||
		path == "/channel/ops/stream" ||
		isChannelOpReportPath(path) ||
		strings.HasPrefix(path, "/state/")
}

// isChannelOpReportPath reports whether path is a POST /channel/ops/{id}/ack or
// /done, the other leader-exempt /channel/ops routes (D-11). {id} is an opaque
// bus-assigned identifier, never a further path segment, so a prefix/suffix check
// is exact without needing the mux's own pattern match.
func isChannelOpReportPath(path string) bool {
	const prefix = "/channel/ops/"
	for _, suffix := range []string{"/ack", "/done"} {
		if strings.HasPrefix(path, prefix) && strings.HasSuffix(path, suffix) &&
			len(path) > len(prefix)+len(suffix) {
			return true
		}
	}
	return false
}

// auth is the foundation's bearer-token wrappers, bound to this Server's
// credentials. The settings are read per request, so a token set after the
// mux is built is the one a request meets.
func (s *Server) auth() httpmux.Auth {
	return httpmux.Auth{
		Settings: func() httpmux.Settings {
			return httpmux.Settings{
				AdapterToken:   s.AdapterToken,
				StateReadToken: s.StateReadToken,
				CommandToken:   s.CommandToken,
				Client:         s.Client,
				Control:        s.Namespaces.Control,
			}
		},
		ChannelToken: channelsmod.DeriveAdapterToken,
		SignalToken:  channelsmod.DeriveSignalAdapterToken,
	}
}

// adapterAuth guards /channel/*: the master token has full scope, a derived
// per-adapter token is scoped to that adapter's name.
func (s *Server) adapterAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.auth().Adapter(next)
}

// commandAuth guards /command/* with its own flat credential.
func (s *Server) commandAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.auth().Command(next)
}

// stateAuth guards /state/*: the master token, STATE_READ_TOKEN, or a derived
// adapter token whose CR sets spec.stateAccess.
func (s *Server) stateAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.auth().State(next)
}

// anyAdapterAuth accepts the master token or ANY derived adapter token.
func (s *Server) anyAdapterAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.auth().AnyAdapter(next)
}

// adapterParam reads the contract's adapter selector. The retired `type`
// parameter is refused loudly rather than treated as absent: an outdated
// adapter must fail visibly instead of being served an empty list and looking
// healthy while delivering nothing.
func adapterParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	if name := r.URL.Query().Get(queryAdapter); name != "" {
		return name, true
	}
	if r.URL.Query().Get(queryType) != "" {
		httptransport.WriteJSON(w, 400, map[string]string{fieldError: "the 'type' parameter was renamed to 'adapter' (it names the adapter CR)"})
		return "", false
	}
	httptransport.WriteJSON(w, 400, map[string]string{fieldError: "missing adapter"})
	return "", false
}

// contractOK enforces the outbound message contract handshake on the ops
// long-poll: an adapter declares `contract=<version>` and is refused otherwise.
//
// Without it the failure is silent and baffling. An adapter built against the
// string-valued contract reads `op.text`, finds nothing, and posts empty
// messages forever — healthy-looking, delivering nothing. So the check is at the
// door, and the 400 names the version to build against, exactly as the retired
// `?type=` parameter names its replacement.
//
// channelsmod.PreviousContractVersion ("3") is also served for one manager release
// (design D-f): s.RetiredRoutesGraceOver false (the default) accepts it
// identically to channelsmod.ContractVersion; once true, "3" is refused with this
// same 400, naming "4" as the version to build against.
func (s *Server) contractOK(w http.ResponseWriter, r *http.Request) bool {
	got := r.URL.Query().Get(queryContract)
	if got == channelsmod.ContractVersion {
		return true
	}
	if got == channelsmod.PreviousContractVersion && !s.RetiredRoutesGraceOver {
		return true
	}
	detail := "this adapter declared no outbound contract version"
	if got != "" {
		detail = fmt.Sprintf("this adapter speaks contract %q", got)
	}
	httptransport.WriteJSON(w, 400, map[string]string{fieldError: fmt.Sprintf(
		"%s; the manager serves %q. Ops carry a TYPED message (op.message{kind,body,…}) and a topic "+
			"descriptor (op.topic{…}), never rendered text — an adapter reading op.text would post empty "+
			"messages. Render the message kinds and request /channel/ops?adapter=…&contract=%s",
		detail, channelsmod.ContractVersion, channelsmod.ContractVersion)})
	return false
}

// scopeAllows enforces the per-adapter type scope; master-token requests
// (empty scope) pass everything.
func scopeAllows(r *http.Request, channelType string) bool {
	scope := httpmux.ScopeFrom(r.Context())
	return scope == "" || scope == channelType
}

func forbidScope(w http.ResponseWriter) {
	httptransport.WriteJSON(w, 403, map[string]string{fieldError: "token is scoped to another channel type"})
}
