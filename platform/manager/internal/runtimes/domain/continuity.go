package domain

// The three places a runtime may keep a conversation's context, as the
// AgentRuntime declares them. An empty declaration is the bootstrap fallback,
// which is the reference runtime and keeps context on its volume.
const (
	ContextOnVolume = "volume"
	ContextExternal = "external"
	ContextNone     = "none"
)

// ContinuityPossible reports whether a conversation on a backend can carry
// context between runs at all.
//
// A runtime keeping context on its context volume, in a deployment that provides
// none, can never continue anything: the pod exits on its idle timeout — a
// minute by default — and takes the context with it. Saying so BEFORE promising
// continuity is what separates a configuration the operator chose from a loss,
// and stops every follow-up failing for the former.
func ContinuityPossible(contextStorage, contextClaim string) bool {
	switch contextStorage {
	case ContextNone:
		return false
	case ContextExternal:
		return true // stored somewhere the operator does not provide
	default:
		// `volume`, and the empty bootstrap case which is the reference runtime
		return contextClaim != ""
	}
}
