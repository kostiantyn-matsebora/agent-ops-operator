package controlplane

import (
	"net/http"

	httptransport "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-http"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	probePattern    = "/control-plane/probes/{name}"
	catchAllPattern = "/control-plane/"
	authDomain      = "controlPlaneToken"
	msgNoHandler    = "no control-plane handler for this route"
)

// RegisterRoutes wires the whole /control-plane/* surface onto mux, every
// route guarded by Auth(token, ...). ControlPlaneProbe is the one kind with
// a handler today; a future resident gets its own route pair, registered
// here beside it, following the same Auth-wrapped shape.
//
// Go's http.ServeMux (1.22+) resolves the most specific registered pattern,
// so probePattern is preferred over the catch-all below
// for any request it matches. Any OTHER path under /control-plane/ — a kind
// this package does not yet handle, or a method neither probes route
// accepts — falls through to unknownKind, which answers 404 without
// touching any object: a request for an unhandled kind must find nothing,
// exactly as if the route did not exist, never partially create, read or
// modify a different kind's data.
func RegisterRoutes(mux *http.ServeMux, token string, writer client.Writer, reader client.Reader, namespace string) {
	probes := &ProbeHandler{Writer: writer, Reader: reader, Namespace: namespace}
	for _, rt := range routes(probes) {
		pattern := rt.pattern
		if rt.method != "" {
			pattern = rt.method + " " + rt.pattern
		}
		mux.HandleFunc(pattern, Auth(token, rt.handler))
	}
}

// route is one row of the /control-plane/* registration table.
type route struct {
	method  string // "" registers the pattern for every method
	pattern string
	handler http.HandlerFunc
}

// routes is the registration table RegisterRoutes builds the mux from.
func routes(probes *ProbeHandler) []route {
	return []route{
		{http.MethodPut, probePattern, probes.Put},
		{http.MethodGet, probePattern, probes.Get},
		{"", catchAllPattern, unknownKind},
	}
}

// RouteInfo names one registered /control-plane/* route for the action-table
// test: its method, pattern and auth domain.
type RouteInfo struct {
	Method  string
	Pattern string
	Auth    string
}

// RouteTable returns every route RegisterRoutes serves, derived from the
// same table the registration reads — the action-table test compares it
// with docs/contracts/actions.md.
func RouteTable() []RouteInfo {
	out := make([]RouteInfo, 0, 3)
	for _, rt := range routes(&ProbeHandler{}) {
		out = append(out, RouteInfo{Method: rt.method, Pattern: rt.pattern, Auth: authDomain})
	}
	return out
}

func unknownKind(w http.ResponseWriter, r *http.Request) {
	httptransport.WriteJSON(w, http.StatusNotFound, errBody(msgNoHandler))
}
