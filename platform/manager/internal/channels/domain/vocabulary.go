package domain

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"

// The vocabulary is the channels contract's: conversations composes it too.
type (
	EntryKind  = contract.EntryKind
	Position   = contract.Position
	Entry      = contract.Entry
	Vocabulary = contract.Vocabulary
)

const (
	ListCommand        = contract.ListCommand
	RetiredListCommand = contract.RetiredListCommand
	CloseCommand       = contract.CloseCommand
	ExitCommand        = contract.ExitCommand
	KindBuiltin        = contract.KindBuiltin
	KindPipeline       = contract.KindPipeline
	KindCoordinator    = contract.KindCoordinator
	PositionGeneral    = contract.PositionGeneral
	PositionThread     = contract.PositionThread
)

// Builtins are the manager's own commands.
func Builtins() []Entry { return contract.Builtins() }

// IsListCommand reports whether a command name asks for the Pipeline listing.
func IsListCommand(name string) bool { return contract.IsListCommand(name) }

// ReservedCommands are the names a Pipeline cannot be reached by.
func ReservedCommands() []string { return contract.ReservedCommands() }

// RevisionOf derives a revision from the entries themselves.
func RevisionOf(entries []Entry) string { return contract.RevisionOf(entries) }
