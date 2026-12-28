package core

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"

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

// Resource plurals: the Kubernetes API's name for each kind the console reads.
// The names are the kernel's; these are the core's own short forms.
const (
	kindAgentCapabilities = kernel.KindAgentCapabilities
	kindAgentProfiles     = kernel.KindAgentProfiles
	kindAgentRuntimes     = kernel.KindAgentRuntimes
	kindChannels          = kernel.KindChannels
	kindChannelAdapters   = kernel.KindChannelAdapters
	kindConversations     = kernel.KindConversations
	kindCoordinators      = kernel.KindCoordinators
	kindMCPConfigs        = kernel.KindMCPConfigs
	kindMCPToolsets       = kernel.KindMCPToolsets
	kindPipelines         = kernel.KindPipelines
	kindSignalAdapters    = kernel.KindSignalAdapters
	kindSignals           = kernel.KindSignals
	kindSignalSources     = kernel.KindSignalSources
	kindCronJobs          = kernel.KindCronJobs
	kindDeployments       = kernel.KindDeployments
	kindPods              = kernel.KindPods
)
