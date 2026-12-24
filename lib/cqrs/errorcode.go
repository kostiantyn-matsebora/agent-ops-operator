package cqrs

// ErrorCode is the closed vocabulary a refusal carries. Retryability is
// derived from the code (Retryable) — nothing else decides it. Both
// processors refuse with this same set.
type ErrorCode string

const (
	CodeNotFound           ErrorCode = "not_found"
	CodePreconditionFailed ErrorCode = "precondition_failed"
	CodeUnauthorized       ErrorCode = "unauthorized"
	CodeForbidden          ErrorCode = "forbidden"
	CodeConflict           ErrorCode = "conflict"
	CodeUnavailable        ErrorCode = "unavailable"
	CodeInvalidCommand     ErrorCode = "invalid_command"
	CodeInternal           ErrorCode = "internal"
)

// isKnownCode reports membership of the closed set ErrorCode may hold after
// normalize.
func isKnownCode(c ErrorCode) bool {
	switch c {
	case CodeNotFound, CodePreconditionFailed, CodeUnauthorized, CodeForbidden,
		CodeConflict, CodeUnavailable, CodeInvalidCommand, CodeInternal:
		return true
	default:
		return false
	}
}

// Retryable reports whether a failure of this code earns another attempt
// with backoff (conflict, unavailable, internal) or goes straight to dead
// (not_found, precondition_failed, forbidden, invalid_command). A code
// outside the closed set reports false. Retryable stays total so a caller
// holding a raw value cannot panic on it.
func (c ErrorCode) Retryable() bool {
	switch c {
	case CodeConflict, CodeUnavailable, CodeInternal:
		return true
	default:
		return false
	}
}

// ParseErrorCode is the one boundary where a producer's raw string becomes
// an ErrorCode: an unknown code is recorded as internal. A consumer handler
// calls it on whatever a downstream failure reported before failing a task.
func ParseErrorCode(raw string) ErrorCode {
	return normalizeCode(ErrorCode(raw))
}

// normalizeCode maps any value outside the closed set to CodeInternal.
func normalizeCode(c ErrorCode) ErrorCode {
	if isKnownCode(c) {
		return c
	}
	return CodeInternal
}

// KnownCode reports whether c is one of the closed set. The
// contract Error uses it to REFUSE a code outside the set (unlike Fail's
// defensive normalization, a contract error is never silently rewritten).
func KnownCode(c ErrorCode) bool {
	return isKnownCode(c)
}
