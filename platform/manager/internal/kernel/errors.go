package kernel

import (
	"errors"
	"fmt"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

// The closed error vocabulary is the library's own: both processors refuse
// with one set of codes, so a module speaks it too and a caller reads a
// refusal the same way whichever module produced it. These are the same
// types, not copies.

// ErrorCode is one word of the closed refusal vocabulary.
type ErrorCode = cqrs.ErrorCode

// Refusal is a refusal: a code from the closed set and a detail, keeping the
// underlying cause reachable through errors.Is and errors.As.
type Refusal = cqrs.Error

// The codes. A code outside this set is never produced; cqrs refuses it.
const (
	CodeNotFound           = cqrs.CodeNotFound
	CodePreconditionFailed = cqrs.CodePreconditionFailed
	CodeUnauthorized       = cqrs.CodeUnauthorized
	CodeForbidden          = cqrs.CodeForbidden
	CodeConflict           = cqrs.CodeConflict
	CodeUnavailable        = cqrs.CodeUnavailable
	CodeInvalidCommand     = cqrs.CodeInvalidCommand
	CodeInternal           = cqrs.CodeInternal
)

// ErrModuleAbsent is the cause a refusal carries when a call names a module
// that is not composed into this process. Match it with errors.Is.
var ErrModuleAbsent = errors.New("module is not composed")

// Refuse builds a refusal with a code from the closed set and a detail that
// names what was refused.
func Refuse(code ErrorCode, detail string) *Refusal {
	return cqrs.Wrap(code, detail, nil)
}

// RefuseWrapped is Refuse keeping the underlying cause reachable.
func RefuseWrapped(code ErrorCode, detail string, cause error) *Refusal {
	return cqrs.Wrap(code, detail, cause)
}

// Absent is the refusal for a call to a module this process does not
// compose. It is `unavailable`, which the vocabulary marks retryable: the
// module may be composed by a replica or a later start.
func Absent(module ModuleName) *Refusal {
	return cqrs.Wrap(CodeUnavailable, fmt.Sprintf("module %q is not composed", module), ErrModuleAbsent)
}

// CodeOf reports the code an error carries. An error that is not a refusal is
// `internal`, and nil is the empty code, so a caller can switch on it without
// a nil check of its own.
func CodeOf(err error) ErrorCode {
	if err == nil {
		return ""
	}
	var r *Refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return CodeInternal
}
