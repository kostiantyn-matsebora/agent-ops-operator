package kernel

// The three words a conversation is known by (terminology.md, "A
// Conversation's three identifiers"). They are distinct types so a name can
// never be passed where the system identity is wanted: that mix-up is the
// name-reuse hazard the conversation-identity change closed.

// ConversationName is the readable word-chain — the store key and the pod
// name. What a person types. Unique only among live records.
type ConversationName string

// ConversationID is the system identity, minted by the backend at creation
// and new for every life of a name. Every system reference holds this.
type ConversationID string

// CorrelationID is a signal's adopted initiation id: a key many conversations
// can share over time, never the identity of one.
type CorrelationID string

// ModuleName names a module of the manager (design D3). It is how a refusal
// says which module a call could not reach.
type ModuleName string

func (n ConversationName) String() string { return string(n) }
func (i ConversationID) String() string   { return string(i) }
func (c CorrelationID) String() string    { return string(c) }
func (m ModuleName) String() string       { return string(m) }
