package handler

import (
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// A held report that says the context was lost is recorded as the install's
// outage, not this conversation's loss — the wording the flag-parameter path
// wrote: reason ContextStoreUnavailable, the held prefix, the runtime's reason.
func TestAHeldUnavailableReportIsRecordedAsTheInstallsOutage(t *testing.T) {
	c := &state.ConversationRecord{}
	recordHeldReport(c, &contract.WorkDone{Continuity: contract.ContinuityUnavailable, ContinuityReason: "volume gone"}, "")

	cond := c.FindCondition(ConditionContextContinuity)
	if cond == nil || cond.Status != state.ConditionFalse || cond.Reason != "ContextStoreUnavailable" {
		t.Fatalf("condition = %+v", cond)
	}
	want := "held: contexts are unreachable across this install, so this " +
		"message waits rather than being answered without its history — volume gone"
	if cond.Message != want {
		t.Fatalf("message = %q, want %q", cond.Message, want)
	}
}

// With no reason the runtime's default wording is what follows the prefix.
func TestAHeldUnavailableReportWithoutAReasonKeepsTheDefaultWording(t *testing.T) {
	c := &state.ConversationRecord{}
	recordHeldReport(c, &contract.WorkDone{Continuity: contract.ContinuityUnavailable}, "")
	cond := c.FindCondition(ConditionContextContinuity)
	if cond == nil || !strings.HasSuffix(cond.Message, "the runtime could not reach the context it was given") {
		t.Fatalf("condition = %+v", cond)
	}
}

// An unheld report is the ordinary loss.
func TestAnUnheldUnavailableReportIsTheConversationsOwnLoss(t *testing.T) {
	c := &state.ConversationRecord{}
	applyReport(c, &contract.WorkDone{Continuity: contract.ContinuityUnavailable, ContinuityReason: "volume gone"}, "")
	cond := c.FindCondition(ConditionContextContinuity)
	if cond == nil || cond.Reason != "ContextUnavailable" || cond.Message != "volume gone" {
		t.Fatalf("condition = %+v", cond)
	}
}

// A held report that makes no claim leaves an earlier condition untouched: the
// flag-parameter path only reworded a condition the report itself wrote.
func TestAHeldReportMakingNoClaimLeavesAnEarlierConditionAlone(t *testing.T) {
	c := &state.ConversationRecord{}
	applyReport(c, &contract.WorkDone{Continuity: contract.ContinuityUnavailable, ContinuityReason: "volume gone"}, "")
	before := *c.FindCondition(ConditionContextContinuity)

	recordHeldReport(c, &contract.WorkDone{}, "")

	if got := *c.FindCondition(ConditionContextContinuity); got != before {
		t.Fatalf("condition changed: %+v -> %+v", before, got)
	}
}
