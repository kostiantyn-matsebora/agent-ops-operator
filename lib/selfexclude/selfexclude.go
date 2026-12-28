// Package selfexclude holds the matching primitives behind the no-signal-loops
// invariant: an observing signal adapter must never emit a signal about
// agent-ops' own machinery, or the system re-ingests its own output as input.
//
// Only the primitives live here — name prefix, name/text markers, agent-ops
// labels and the conversations-namespace test. Which of them an adapter
// applies, in what order, and what its subject is (a pod event, a log record)
// stays in the adapter. None of these is configurable by design: an editable
// loop breaker is not a loop breaker.
package selfexclude

import "strings"

// OwnLabelKeyPrefix marks any label key agent-ops stamps on its objects.
// Prefix-matching the KEY keeps a future label from silently escaping.
const OwnLabelKeyPrefix = "agentops.dev/"

// AppLabelKey is the label whose value names a workload's app.
const AppLabelKey = "app.kubernetes.io/name"

// OwnedNamePrefixes are the workload names agent-ops gives its own pods:
// runtime pods, MCP ConfigMaps, channel and signal adapter workloads, the
// console's two workloads, and the housekeeping and context-probe CronJobs'
// pods. Matching the name needs no API read, so it holds before any cache is
// warm.
var OwnedNamePrefixes = []string{ //nolint:gochecknoglobals // exported read-only lookup table, part of the public API
	"agentops-conv-",
	"agentops-mcp-conv-",
	"agentops-adapter-",
	"agentops-console-",
	"agentops-signal-",
	"agentops-housekeeping-",
	"agentops-context-probe-",
}

// OwnedAppLabels are the AppLabelKey values agent-ops stamps on its workloads.
var OwnedAppLabels = map[string]bool{ //nolint:gochecknoglobals // exported read-only lookup table, part of the public API
	"agentops-runtime":        true,
	"agentops-manager":        true,
	"agentops-adapter":        true,
	"agentops-signal-adapter": true,
	"agentops-context-probe":  true,
}

// NamePrefix reports the first of prefixes that name starts with.
func NamePrefix(name string, prefixes []string) (string, bool) {
	for _, p := range prefixes {
		if strings.HasPrefix(name, p) {
			return p, true
		}
	}
	return "", false
}

// OwnedName is NamePrefix over OwnedNamePrefixes.
func OwnedName(name string) (string, bool) {
	return NamePrefix(name, OwnedNamePrefixes)
}

// Marker reports the first of markers contained, case-insensitively, in any of
// the given texts. Markers are matched as given and expected lower-case.
func Marker(markers []string, texts ...string) (string, bool) {
	haystack := strings.ToLower(strings.Join(texts, " "))
	for _, m := range markers {
		if strings.Contains(haystack, m) {
			return m, true
		}
	}
	return "", false
}

// OwnedLabels reports whether a label set marks an agent-ops workload: an
// owned app-name value, or any key under OwnLabelKeyPrefix.
func OwnedLabels(labels map[string]string) bool {
	if OwnedAppLabels[labels[AppLabelKey]] {
		return true
	}
	for k := range labels {
		if strings.HasPrefix(k, OwnLabelKeyPrefix) {
			return true
		}
	}
	return false
}

// InConversationsNamespace reports whether namespace is the conversations
// namespace of a SPLIT release: conversations is set, differs from own (the
// adapter's namespace), and equals namespace. Equal or empty values are the
// single-namespace layout, where this never applies — no branch on whether
// they differ anywhere else.
func InConversationsNamespace(namespace, conversations, own string) bool {
	return conversations != "" && conversations != own && namespace == conversations
}

// InOwnNamespace reports whether namespace is the adapter's own, never true
// while own is empty.
func InOwnNamespace(namespace, own string) bool {
	return own != "" && namespace == own
}
