package domain

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/contract"

// MoveRuleName names the rule behind the corrective input (contract.MoveRuleName).
const MoveRuleName = contract.MoveRuleName

// MoveInputID is the stable id of the corrective input one run's miss appends.
func MoveInputID(conversation, runID string) string { return contract.MoveInputID(conversation, runID) }
