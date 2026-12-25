package domain

import (
	"errors"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
)

// CodeFor is the one classification of a coordination refusal: a bad token is
// unauthorized, a spent parallelism cap a retryable conflict, every scope
// refusal forbidden and anything else internal. The HTTP status derives from
// it, and so does the code a failed task records, so the two surfaces cannot
// drift apart.
func CodeFor(err error) cqrs.ErrorCode {
	switch {
	case errors.Is(err, contract.ErrWrongToken):
		return cqrs.CodeUnauthorized
	case errors.Is(err, contract.ErrMaxParallelMembers):
		return cqrs.CodeConflict
	case isScopeRefusal(err):
		return cqrs.CodeForbidden
	default:
		return cqrs.CodeInternal
	}
}

func isScopeRefusal(err error) bool {
	for _, refusal := range []error{
		contract.ErrNotCoordinatorRoot, contract.ErrUnknownAgent, contract.ErrCoordinatorCycle,
		contract.ErrMaxAgents, contract.ErrOutOfScope, contract.ErrOutOfSubtree,
		contract.ErrCannotCloseHumanRoot, contract.ErrNoCoordinatorScope, contract.ErrCallerClosed,
	} {
		if errors.Is(err, refusal) {
			return true
		}
	}
	return false
}
