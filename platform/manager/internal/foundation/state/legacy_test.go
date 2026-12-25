package state

import (
	"slices"
	"testing"
)

func legacyRecord() *ConversationRecord {
	return &ConversationRecord{
		Inputs:            []InputItem{{ID: "done"}, {ID: "running"}, {ID: "fresh"}},
		ProcessedInputIDs: []string{"done"},
		Inflight:          &InflightRun{RunID: "r1", InputIDs: []string{"running"}},
	}
}

func ids(items []InputItem) []string {
	out := make([]string, 0, len(items))
	for _, in := range items {
		out = append(out, in.ID)
	}
	return out
}

func TestLegacyInputsAreSplitByWhatARunConsumed(t *testing.T) {
	r := legacyRecord()
	if got := ids(r.LegacyPendingInputs()); !slices.Equal(got, []string{"fresh"}) {
		t.Fatalf("pending = %v, want only the input no run touched", got)
	}
	if got := ids(r.LegacyProcessedInputs()); !slices.Equal(got, []string{"done"}) {
		t.Fatalf("processed = %v", got)
	}
	if got := ids(r.LegacyRunInputs([]string{"running"})); !slices.Equal(got, []string{"running"}) {
		t.Fatalf("run inputs = %v", got)
	}
}

func TestAReportedLegacyRunMarksItsInputsProcessed(t *testing.T) {
	r := legacyRecord()
	r.MarkLegacyRunProcessed()
	if !slices.Equal(r.ProcessedInputIDs, []string{"done", "running"}) {
		t.Fatalf("processed ids = %v", r.ProcessedInputIDs)
	}
	r.Inflight = nil
	if got := ids(r.LegacyPendingInputs()); !slices.Equal(got, []string{"fresh"}) {
		t.Fatalf("the reported run's input must not become pending again, got %v", got)
	}
}

func TestMarkLegacyRunProcessedKeepsTheNewestIDs(t *testing.T) {
	r := &ConversationRecord{Inflight: &InflightRun{InputIDs: []string{"new"}}}
	for i := 0; i < legacyProcessedBound; i++ {
		r.ProcessedInputIDs = append(r.ProcessedInputIDs, "old")
	}
	r.MarkLegacyRunProcessed()
	if len(r.ProcessedInputIDs) != legacyProcessedBound || r.ProcessedInputIDs[legacyProcessedBound-1] != "new" {
		t.Fatalf("bounded newest-last, got %d ids ending %q", len(r.ProcessedInputIDs), r.ProcessedInputIDs[len(r.ProcessedInputIDs)-1])
	}
}

func TestDropLegacyInputsClearsTheGuardsOnceNothingIsLeft(t *testing.T) {
	r := legacyRecord()
	r.Inflight = nil
	r.DropLegacyInputs(map[string]bool{"done": true, "fresh": true})
	if got := ids(r.Inputs); !slices.Equal(got, []string{"running"}) || len(r.ProcessedInputIDs) == 0 {
		t.Fatalf("a record with inputs left keeps its guards: %v %v", got, r.ProcessedInputIDs)
	}
	r.DropLegacyInputs(map[string]bool{"running": true})
	if r.Inputs != nil || r.ProcessedInputIDs != nil {
		t.Fatalf("nothing left, nothing to guard: %+v", r)
	}
}
