package command

import "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"

// The shared vocabulary lives in the cqrs core. The command module
// re-exports it as aliases so the async machinery — and the manager code
// that names these types — reads unchanged. An alias is the SAME type, not
// a copy: command.Kind and cqrs.Kind are identical.

type (
	// Kind refines a message's purpose within one Queue.
	Kind = cqrs.Kind
	// Queue names one FIFO lane of the async transport.
	Queue = cqrs.Queue
	// Key is the ordering key a producer derives for one task.
	Key = cqrs.Key
	// CommandID is the producer-derived dedup key.
	CommandID = cqrs.CommandID //nolint:revive // exported alias of cqrs.CommandID, already part of the public API
	// ErrorCode is the closed refusal vocabulary.
	ErrorCode = cqrs.ErrorCode
)

const (
	KindDefault               = cqrs.KindDefault
	KindOutStable             = cqrs.KindOutStable
	KindOutEphemeral          = cqrs.KindOutEphemeral
	KindOutTopic              = cqrs.KindOutTopic
	KindOutDeleteConversation = cqrs.KindOutDeleteConversation

	CodeNotFound           = cqrs.CodeNotFound
	CodePreconditionFailed = cqrs.CodePreconditionFailed
	CodeForbidden          = cqrs.CodeForbidden
	CodeConflict           = cqrs.CodeConflict
	CodeUnavailable        = cqrs.CodeUnavailable
	CodeInvalidCommand     = cqrs.CodeInvalidCommand
	CodeInternal           = cqrs.CodeInternal
)

// ParseErrorCode normalizes a raw failure string to a closed ErrorCode.
func ParseErrorCode(raw string) ErrorCode { return cqrs.ParseErrorCode(raw) }
