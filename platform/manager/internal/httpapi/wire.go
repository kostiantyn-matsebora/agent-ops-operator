package httpapi

// The manager's HTTP wire contract, named in one place. A field or parameter
// renamed here changes every handler at once; spelling it at each use is the
// failure this avoids (go.md: no magic strings, even used once).

// Path parameters (mux pattern placeholders).
const (
	pathChannel = "channel"
	pathID      = "id"
	pathKey     = "key"
	pathName    = "name"
	pathSource  = "source"
)

// Query parameters.
const (
	queryAdapter  = "adapter"
	queryType     = "type"
	queryChannel  = "channel"
	queryContract = "contract"
	queryConvo    = "convo"
	queryPod      = "pod"
	queryWait     = "wait"
	querySince    = "since"
	queryRef      = "ref"
	queryQueue    = "queue"
	queryThreadID = "threadId"
	queryLimit    = "limit"
)

// HTTP headers.
const (
	headerContentType = "Content-Type"
)

// JSON response fields.
const (
	fieldError         = "error"
	fieldOK            = "ok"
	fieldValue         = "value"
	fieldConversation  = "conversation"
	fieldConversations = "conversations"
	fieldConvo         = "convo"
	fieldInitiationID  = "initiationId"
	fieldItems         = "items"
	fieldAgents        = "agents"
	fieldRoots         = "roots"
	fieldRevision      = "revision"
	fieldChannel       = "channel"
	fieldSource        = "source"
	fieldName          = "name"
	fieldModel         = "model"
	fieldTool          = "tool"
	fieldMember        = "member"
	fieldActor         = "actor"
)

// Status conditions an adapter reports for the object it serves.
const (
	conditionReady     = "Ready"
	reasonAdapterReady = "AdapterReady"
	reasonAdapterError = "AdapterError"
)

// Request bounds.
const (
	// maxContextReportBytes bounds /work/context's body; the sidecar's report
	// is a few counters, never a payload.
	maxContextReportBytes = 16 << 10
	// maxAdapterStateValueBytes bounds one adapter cursor value.
	maxAdapterStateValueBytes = 1 << 10
)

// Refusal details shared by every route that scopes a token to an adapter.
const (
	errScopeOtherAdapter = "token is scoped to another channel type"
	errBadJSONPlain      = "bad json"
)

// isOpsQueryParam reports whether k is a query parameter a channel-ops request
// may carry besides its own.
func isOpsQueryParam(k string) bool {
	return k == queryAdapter || k == queryContract
}
