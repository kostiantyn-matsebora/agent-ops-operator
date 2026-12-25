package store

import (
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
)

func TestSignalIndexesPartitionByPhaseAndSource(t *testing.T) {
	live := &SignalRecord{SourceRef: "a", InitiationID: "i", Phase: phase.Pending}
	absent := &SignalRecord{SourceRef: "a", InitiationID: "i"}
	done := &SignalRecord{SourceRef: "a", InitiationID: "i", Phase: phase.Routed}
	for _, tc := range []struct {
		idx      state.Index[SignalRecord]
		rec      *SignalRecord
		want     string
		isListed bool
	}{
		{SignalNonTerminalBySource, live, "a", true},
		{SignalNonTerminalBySource, absent, "a", true},
		{SignalNonTerminalBySource, done, "", false},
		{SignalNonTerminalByInitiation, live, state.IndexValue("a", "i"), true},
		{SignalNonTerminalByInitiation, done, "", false},
		{SignalBySource, done, "a", true},
		{SignalAll, done, "", true},
	} {
		v, ok := tc.idx.Value(tc.rec)
		if ok != tc.isListed || (ok && v != tc.want) {
			t.Errorf("%s on %q: got (%q, %v), want (%q, %v)", tc.idx.Name(), tc.rec.Phase, v, ok, tc.want, tc.isListed)
		}
	}
}

func TestSignalDeclarationsDeclareTheirIndexesAndTheExpiry(t *testing.T) {
	if len(SignalsDecl.Indexes) != 4 || SignalsDecl.Expiry == nil {
		t.Fatal("signals declare four indexes and an expiry")
	}
	exp := time.Unix(10, 0)
	if got := SignalsDecl.Expiry(&SignalRecord{ExpiresAt: &exp}); got == nil || !got.Equal(exp) {
		t.Fatal("the signal expiry reads ExpiresAt")
	}
	if CooldownsDecl.Expiry != nil || ReceiptsDecl.Expiry != nil {
		t.Fatal("cooldown windows and receipt counters never expire")
	}
	if !SignalsDecl.Declares(SignalAll) || SignalsDecl.Declares(state.NewIndex("undeclared", func(*SignalRecord) (string, bool) { return "", true })) {
		t.Fatal("an index is declared by name")
	}
}
