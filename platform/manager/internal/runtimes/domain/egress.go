package domain

import (
	"sort"
	"strconv"
	"strings"
)

// MCPEndpoints lists `<serverKey>=<host:port>` for every MCP server the
// conversation's wiring bound, which is what the proxy enforces on.
//
// The KEY travels with the address because enforcement happens in the WIRING's
// vocabulary: a server calls its tool `pods_exec`, a toolset calls it
// `mcp__kubernetes__pods_exec`, and only the key bridges the two. Without it
// the proxy would have to take toolset patterns apart to guess, and patterns
// are opaque by contract.
//
// Sorted, so the rendered pod is stable across reconciles: a map iteration
// order leaking into a pod spec is a permanent diff and a permanent rewrite.
func MCPEndpoints(servers map[string]string) []string {
	out := make([]string, 0, len(servers))
	for key, url := range servers {
		if hp := HostPort(url); hp != "" {
			out = append(out, key+"="+hp)
		}
	}
	sort.Strings(out)
	return out
}

// HostPort reduces an endpoint URL to the host:port a redirected connection
// arrives with, defaulting the port from the scheme.
func HostPort(raw string) string {
	rest := raw
	scheme := ""
	if i := strings.Index(rest, "://"); i >= 0 {
		scheme, rest = rest[:i], rest[i+3:]
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" {
		return ""
	}
	if strings.Contains(rest, ":") {
		return rest
	}
	if scheme == "https" {
		return rest + ":443"
	}
	return rest + ":80"
}

// ExcludePortList renders the unredirected ports for the init container.
//
// Every port here is reachable by the agent UNMEDIATED. It is a hole in the
// boundary by construction, which is why it is passed explicitly rather than
// defaulted to something convenient.
func ExcludePortList(ports []int32) string {
	if len(ports) == 0 {
		return ""
	}
	out := make([]string, 0, len(ports))
	for _, p := range ports {
		out = append(out, strconv.Itoa(int(p)))
	}
	return strings.Join(out, ",")
}
