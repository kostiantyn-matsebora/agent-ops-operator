// Package domain holds the conversations module's pure rules: decisions over
// plain values that read no record, no object and no peer.
package domain

// The signal kinds an origination distinguishes. The module's contract carries
// a kind as a string; these are the values its rules decide on.
const (
	KindChat  = "chat"
	KindTask  = "task"
	KindJob   = "job"
	KindAlert = "alert"
)

// OneShot reports whether a signal kind's payload IS the request — a person's
// message or an addressed task — rather than an observation to investigate.
func OneShot(kind string) bool { return kind == KindChat || kind == KindTask }

// NameKind is the name word a conversation's "<kind>-<words>" base uses. It
// follows the signal's own kind, not the input lane, so chat and task (which
// share the task lane) are still told apart at a glance in `kubectl get`.
func NameKind(kind string) string {
	switch kind {
	case KindJob:
		return "job"
	case KindChat:
		return "chat"
	case KindTask:
		return "task"
	default:
		return "alert"
	}
}

// MCPConfigMapName is the ConfigMap a conversation's compiled MCP config is
// mounted from.
func MCPConfigMapName(conversation string) string { return "agentops-mcp-conv-" + conversation }

// Bounded cuts s to at most limit bytes.
func Bounded(s string, limit int) string {
	if len(s) > limit {
		return s[:limit]
	}
	return s
}
