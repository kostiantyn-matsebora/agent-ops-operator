package contract

import (
	"crypto/sha256"
	"encoding/hex"
)

// The names the manager intercepts before any Pipeline lookup. The router
// parses them, the vocabulary publishes them: one spelling here.
const (
	// ListCommand is the name the Pipeline listing parses to.
	ListCommand = "pipelines"
	// RetiredListCommand is the former name. It keeps WORKING, because it is
	// typed by people, but is never published.
	RetiredListCommand = "agents"
	// CloseCommand is the name /close parses to.
	CloseCommand = "close"
	// ExitCommand is the name /exit parses to.
	ExitCommand = "exit"
)

// THE MANAGER SAYS WHAT MAY BE TYPED; THE ADAPTER DECIDES WHAT IT CAN EXPRESS.
//
// A surface can only offer what it can see, and a channel adapter is granted no
// Kubernetes access at all — channel-telegram cannot read a Pipeline and never
// will. So the only component that can tell a surface what is addressable is
// this one.
//
// It publishes the vocabulary UNFILTERED. Which entries a transport can express
// is transport knowledge: Telegram's command names admit no hyphen, Telegram's
// list caps at 100, and neither fact belongs here any more than parse_mode or a
// 4096-character limit does. Nothing in this file may grow a rule that exists to
// suit one transport.

// EntryKind distinguishes a manager command from an addressable Pipeline or
// Coordinator. An adapter filters on properties, not on which array a thing
// arrived in, so all three travel in ONE list.
type EntryKind string

const (
	// KindBuiltin is a command the manager itself intercepts.
	KindBuiltin EntryKind = "builtin"
	// KindPipeline is an addressable Pipeline.
	KindPipeline EntryKind = "pipeline"
	// KindCoordinator is an addressable Coordinator (design D-B). An
	// AgentCapability never appears here — see chat-addressing-discovery.
	KindCoordinator EntryKind = "coordinator"
)

// Position is WHERE an entry is valid. The two positions take disjoint sets:
// addressing a Pipeline works only on a general surface (inside a thread the
// same text is input for the agent), and the commands that end or release a
// conversation work only inside a thread (on a general surface there is no
// conversation to act on).
//
// A surface that can express the distinction offers only what applies where the
// person is typing. One that cannot — Telegram's finest command scope is a
// CHAT, and a forum's general surface and its topics share it — offers the
// union, and the manager's existing usage replies remain the correction.
type Position string

const (
	// PositionGeneral is the surface a conversation starts from.
	PositionGeneral Position = "general"
	// PositionThread is inside an existing conversation's thread.
	PositionThread Position = "thread"
)

// Entry is one thing a person may type.
type Entry struct {
	Kind        EntryKind `json:"kind"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Position    Position  `json:"position"`
	// Icon is how this entry is RECOGNISED in a list — an emoji, or nothing.
	// Published as declared and interpreted no further: whether a surface can
	// draw one, and where it puts it, is that adapter's business.
	Icon string `json:"icon,omitempty"`
	// Profile is the profile answering for a Pipeline or Coordinator entry,
	// empty on a builtin.
	// It is DERIVED from what the Pipeline already declares — no CRD field was
	// added to carry prose here, because a second place to write a name is a
	// second place for it to be wrong.
	Profile string `json:"profile,omitempty"`
}

// Vocabulary is the whole of what may be typed, plus the revision identifying
// it.
type Vocabulary struct {
	Revision string  `json:"revision"`
	Entries  []Entry `json:"entries"`
}

// Builtins are the manager's own commands, in the order a listing shows them.
//
// The retired listing name is absent ON PURPOSE: it still WORKS (see
// RetiredListCommand), but publishing it here would register it into a
// transport's command menu and teach the wrong noun to everyone who reads one.
func Builtins() []Entry {
	return []Entry{
		{Kind: KindBuiltin, Name: ListCommand, Position: PositionGeneral,
			Description: "List the pipelines you can address"},
		{Kind: KindBuiltin, Name: "help", Position: PositionGeneral,
			Description: "Show the pipelines and how to address them"},
		{Kind: KindBuiltin, Name: ExitCommand, Position: PositionThread,
			Description: "Release this conversation's runtime, keep the conversation"},
		{Kind: KindBuiltin, Name: CloseCommand, Position: PositionThread,
			Description: "End this conversation and archive its thread"},
	}
}

// IsListCommand reports whether a command name asks for the Pipeline listing.
// The retired name is accepted here and nowhere else.
func IsListCommand(name string) bool {
	return name == ListCommand || name == RetiredListCommand || name == "help" || name == "start"
}

// ReservedCommands are the names a Pipeline cannot be reached by: interception
// precedes the Pipeline lookup, which is what makes the commands reliable.
func ReservedCommands() []string {
	return []string{ListCommand, RetiredListCommand, "help", "start", ExitCommand, CloseCommand}
}

// RevisionOf derives a revision from the entries themselves.
//
// DERIVED, NEVER STORED: two managers serving the same entries report the same
// revision and a restart changes nothing, so this adds no row to the
// state-durability matrix — it is "derivable from Kubernetes objects".
//
// Hashed over the PUBLISHED FIELDS ONLY. No timestamps, no resourceVersions, no
// conditions beyond the Ready filter that already decided membership: anything
// volatile in here would wake every adapter in the install on an unrelated edit.
func RevisionOf(entries []Entry) string {
	h := sha256.New()
	for _, e := range entries {
		for _, f := range []string{string(e.Kind), e.Name, e.Description, string(e.Position), e.Icon} {
			h.Write([]byte(f))
			h.Write([]byte{0})
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
