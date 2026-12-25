// The /signal/* door's HTTP edge: the contract version every response
// carries, the auth wrapper, and the source lookup the adapter-plumbing
// endpoints share. Accepting a batch, storing a signal, routing it and the
// rules of all three belong to the signals module (internal/signals); this
// file keeps only what is the HTTP server's own.
package httpapi

import (
	"fmt"
	"net/http"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// ---- signal adapter contract (auth + endpoints) -----------------------------

// SignalAdapterContractVersion is the signal-adapter-contract's own version
// (design D-f, channel-output-only) — distinct from chat.ContractVersion
// (the channel wire contract) and from Server.Version (the manager build).
// Sent on every /signal/* response so a reply-capable adapter can tell
// whether this manager understands the conversationId field (2.7.0+) before
// ever sending one: a response carrying no header is an older manager.
const SignalAdapterContractVersion = "2.7.0"

// signalAuth guards /signal/* (constant-time): the master token has full
// scope; a per-SignalAdapter token — derived with the signal-specific context
// and validated by re-derivation against the SignalAdapter list (stateless,
// zero Secret reads) — is scoped to that adapter's name. ChannelAdapter
// tokens validate against no SignalAdapter and get 401 here.
//
// The X-Agentops-Signal-Contract header is set FIRST, before any auth or
// validation outcome, so it reaches a 401 and a 400 refusal exactly as it
// reaches a 200 — every /signal/* route is reached only through this
// wrapper (server.go's route table).
func (s *Server) signalAuth(next http.HandlerFunc) http.HandlerFunc {
	guarded := s.auth().Signal(next)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Agentops-Signal-Contract", SignalAdapterContractVersion)
		guarded(w, r)
	}
}

// signalSource resolves a SignalSource by name, enforcing the token scope.
func (s *Server) signalSource(r *http.Request, w http.ResponseWriter, name string) *agentopsv1alpha1.SignalSource {
	var src agentopsv1alpha1.SignalSource
	if err := s.Reader.Get(r.Context(), types.NamespacedName{Namespace: s.Namespaces.Control, Name: name}, &src); err != nil {
		httptransport.WriteJSON(w, 404, map[string]string{fieldError: fmt.Sprintf("unknown signal source %q", name)})
		return nil
	}
	if !scopeAllows(r, src.Spec.Adapter) {
		forbidScope(w)
		return nil
	}
	return &src
}

// handleSignalStateGet and handleSignalStatePut are the signal-surface
// counterpart of httpapi's handleStateGet/handleStatePut — the source
// resolves and scopes exactly as it always has, and the value moves through
// Stores.AdapterState (design D-4) keyed by SurfaceSignalSource rather than a
// raw annotation patch.

// handleSignalThreads answers GET /signal/threads?channel=&threadId=
// (design D-d/D-i, signal-adapter-contract): a signal adapter that carries
// replies learns a thread's conversationId/correlationId pair without ever
// reading a conversation record — the one lookup a reply-sending adapter
// needs before it can construct one.
//
// Unknown and unbound both answer 404 identically (convByThread already
// collapses them) — the spec is deliberate that neither tells an adapter
// apart from the other, so no probe can distinguish "no such thread" from
// "a thread this channel sees but isn't bound to".
