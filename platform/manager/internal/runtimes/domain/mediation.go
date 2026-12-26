package domain

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
)

// ConditionMediated reports whether every MCP server this conversation binds is
// actually behind the enforcing proxy.
//
// It exists because the dangerous answer is the SILENT one. A conversation with
// mediation enabled and one endpoint the proxy cannot parse is not "mostly
// mediated" — it has an unenforced path, and an operator who enabled the
// feature has every reason to believe otherwise. See design decision D7.
const ConditionMediated = contract.ConditionEgressMediated

const (
	// ReasonAllEndpointsMediated: every bound server is enforced.
	ReasonAllEndpointsMediated = "AllEndpointsMediated"
	// ReasonEndpointNotEnforceable: a bound server's transport cannot be read,
	// so its tool calls pass unexamined.
	ReasonEndpointNotEnforceable = "EndpointNotEnforceable"
	// ReasonOpaqueConfig: a hand-written mcp.json. Its servers are unknown to
	// the operator by construction, so nothing can be claimed about them.
	ReasonOpaqueConfig = "OpaqueConfig"
)

// MediationVerdict is what mediation actually covers for one conversation.
type MediationVerdict struct {
	// Enforced is true only when every bound server is behind the proxy.
	Enforced bool
	Reason   string
	Message  string
}

// OpaqueMediation is the verdict for a hand-written mcp.json: its servers are
// unknown to the operator by construction, so nothing can be claimed about them.
func OpaqueMediation() MediationVerdict {
	return MediationVerdict{
		Reason: ReasonOpaqueConfig,
		Message: "a raw mcp.json is bound, so its servers are opaque to the manager " +
			"and cannot be confirmed mediated",
	}
}

// JudgeEndpoints judges what mediation covers for a conversation that asked for
// it and compiled its endpoints: endpoints maps each network server's key to its
// URL.
//
// Detection is MANAGER-SIDE and needs no report from the proxy: the manager
// compiled the endpoints, so it already knows their transports. A reporting
// channel from the pod would need a credential and an endpoint, to carry a fact
// the manager holds first.
func JudgeEndpoints(endpoints map[string]string) MediationVerdict {
	var unenforceable []string
	for key, url := range endpoints {
		if !enforceableEndpoint(url) {
			unenforceable = append(unenforceable, fmt.Sprintf("%s (%s)", key, schemeOf(url)))
		}
	}
	if len(unenforceable) > 0 {
		sort.Strings(unenforceable)
		return MediationVerdict{
			Reason: ReasonEndpointNotEnforceable,
			Message: fmt.Sprintf("tool calls to %s are forwarded WITHOUT enforcement: "+
				"the proxy reads MCP over plain HTTP and does not terminate TLS",
				strings.Join(unenforceable, ", ")),
		}
	}
	return MediationVerdict{
		Enforced: true,
		Reason:   ReasonAllEndpointsMediated,
		Message:  fmt.Sprintf("%d bound MCP server(s) enforced by the egress proxy", len(endpoints)),
	}
}

// enforceableEndpoint reports whether the proxy can read this transport.
//
// Plain HTTP only. Enforcing an https endpoint would mean terminating TLS
// inside the pod that runs untrusted model output, which is a bigger hole than
// the one being closed — so it is REPORTED instead, deliberately.
func enforceableEndpoint(url string) bool {
	return schemeOf(url) == "http"
}

func schemeOf(url string) string {
	if i := strings.Index(url, "://"); i >= 0 {
		return strings.ToLower(url[:i])
	}
	return ""
}
