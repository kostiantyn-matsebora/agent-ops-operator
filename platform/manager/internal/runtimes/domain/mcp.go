package domain

import (
	"regexp"
	"strings"
)

var envUnsafe = regexp.MustCompile(`[^A-Z0-9_]`)

// MCPEnvName is the pod env var carrying one secret-backed header or env value
// of an MCP server. mcp.json holds only the "${NAME}" placeholder: the manager
// never reads secret material, the kubelet resolves the variable.
func MCPEnvName(server, header string) string {
	s := strings.ToUpper(server + "_" + header)
	return "MCP_" + envUnsafe.ReplaceAllString(s, "_")
}
