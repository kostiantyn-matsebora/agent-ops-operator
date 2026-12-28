// Package contract is the console channel adapter's plain data: the op as the
// manager's stream carries it. The adapter component offers nothing else to
// another component — it is a consumer of the manager and a caller of the
// conversations module's contract.
package contract

// Op mirrors the manager's outbound operation shape.
type Op struct {
	ID           string     `json:"id"`
	Channel      string     `json:"channel"`
	Conversation string     `json:"conversation,omitempty"`
	Kind         string     `json:"kind"` // ensure-topic | send | close-topic | delete-conversation
	ThreadID     *string    `json:"threadId,omitempty"`
	Message      *OpMessage `json:"message,omitempty"`
}

// OpMessage is one SEMANTIC outbound message.
type OpMessage struct {
	Kind       string            `json:"kind"`
	Body       string            `json:"body,omitempty"`
	Pipeline   string            `json:"pipeline,omitempty"`
	Source     string            `json:"source,omitempty"`
	Title      string            `json:"title,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Severity   string            `json:"severity,omitempty"`
	InputRef   string            `json:"inputRef,omitempty"`
	OriginKind string            `json:"originKind,omitempty"`
	Origin     string            `json:"origin,omitempty"`
	Sender     string            `json:"sender,omitempty"`
	Status     string            `json:"status,omitempty"`
	Level      string            `json:"level,omitempty"`
	Choices    []OpChoice        `json:"choices,omitempty"`
	InReplyTo  string            `json:"inReplyTo,omitempty"`
}

// OpChoice is one offered action.
type OpChoice struct {
	Label   string `json:"label"`
	Command string `json:"command"`
}
