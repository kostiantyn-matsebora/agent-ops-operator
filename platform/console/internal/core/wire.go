package core

// wire.go: the console's wire vocabulary in one place — HTTP header names,
// media types, the JSON error field, and the
// Kubernetes watch / SSE event names. Every one is a contract with a peer (the
// browser, the manager, the API server), so a rename is one edit here and the
// compiler finds every user.

// HTTP headers and the values the console sets on them.
const (
	headerAuthorization   = "Authorization"
	headerAccept          = "Accept"
	headerContentType     = "Content-Type"
	headerCacheControl    = "Cache-Control"
	headerXAccelBuffering = "X-Accel-Buffering"
	headerForwardedProto  = "X-Forwarded-Proto"
	headerIfNoneMatch     = "If-None-Match"
	headerAcceptEncoding  = "Accept-Encoding"

	bearerPrefix = "Bearer "
)

// Media types.
const (
	mimeJSON        = "application/json"
	mimeEventStream = "text/event-stream"
)

// fieldError is the key of every error body the console writes.
const fieldError = "error"

// Kubernetes watch frame types (metav1.WatchEvent).
const (
	watchAdded    = "ADDED"
	watchModified = "MODIFIED"
	watchDeleted  = "DELETED"
	watchBookmark = "BOOKMARK"
	watchError    = "ERROR"
)

// Resource plurals: the Kubernetes API's name for each kind the console reads,
// and the kind string its own JSON carries.
const (
	kindAgentCapabilities = "agentcapabilities"
	kindAgentProfiles     = "agentprofiles"
	kindAgentRuntimes     = "agentruntimes"
	kindChannels          = "channels"
	kindChannelAdapters   = "channeladapters"
	kindConversations     = "conversations"
	kindCoordinators      = "coordinators"
	kindMCPConfigs        = "mcpconfigs"
	kindMCPToolsets       = "mcptoolsets"
	kindPipelines         = "pipelines"
	kindSignalAdapters    = "signaladapters"
	kindSignals           = "signals"
	kindSignalSources     = "signalsources"
	kindCronJobs          = "cronjobs"
	kindDeployments       = "deployments"
	kindPods              = "pods"
)
