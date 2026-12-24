// Package cqrs is the shared core of the command and query processor
// library: the message contracts both processors carry, the closed error
// code set, the middleware chain, and the typed client of the manager.
//
// It is stdlib-only. The command processor lives in cqrs-command, the query
// processor in cqrs-query, and the NATS async extension in
// cqrs-command-nats. The processors are the public nouns; this package is
// the common implementation they are built from.
package cqrs

// Kind refines a message's purpose. A command kind names a registered
// command; a query kind names a registered query. The "out" family declares
// four kinds for outbound channel messages (see cqrs-command's inventory).
type Kind string

// KindDefault is the kind of a queue that declares no distinct kinds.
const KindDefault Kind = ""

// The kinds of the "out" family (the channel hand-over inventory).
const (
	KindOutStable             Kind = "stable"
	KindOutEphemeral          Kind = "ephemeral"
	KindOutTopic              Kind = "topic"
	KindOutDeleteConversation Kind = "delete-conversation"
)

// Queue names one FIFO lane of the async transport. "conv" and "in.signal"
// are used literally; "out.<channel>" is a family. Opaque to the core.
type Queue string

// Key is the ordering key a producer derives for one command. Opaque — it
// is compared for equality only, never parsed. Commands sharing a Key
// within a Queue are serialized.
type Key string

// CommandID is the producer-derived dedup key, distinct from a task's own
// UID. A repeated async submit under one CommandID is suppressed within the
// queue's dedup window. A sync Send runs every call regardless.
type CommandID string
