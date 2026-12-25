package state

import "slices"

// This file is the whole of what the manager still does with the record's own
// input list (ConversationRecord.Inputs, ProcessedInputIDs, InflightRun.InputIDs).
// A release before conversation-inputs-on-convoy-queues kept inputs there, and
// a replica of it still running during a rollout appends there. Release N moves
// every such input to the input queue (controller.InputMigrationSweeper) and
// reads nothing else from the record. Release N+1 deletes this file and the
// three fields with it.

// legacyProcessedBound is how many processed ids the record kept.
const legacyProcessedBound = 50

// HasLegacyInputs reports whether the record's own input list holds anything.
func (r *ConversationRecord) HasLegacyInputs() bool { return len(r.Inputs) > 0 }

// LegacyPendingInputs lists the record inputs that are neither processed nor
// part of a run an earlier release dispatched and has not yet reported.
func (r *ConversationRecord) LegacyPendingInputs() []InputItem {
	done := map[string]bool{}
	for _, id := range r.ProcessedInputIDs {
		done[id] = true
	}
	if r.Inflight != nil {
		for _, id := range r.Inflight.InputIDs {
			done[id] = true
		}
	}
	var out []InputItem
	for _, in := range r.Inputs {
		if !done[in.ID] {
			out = append(out, in)
		}
	}
	return out
}

// LegacyProcessedInputs lists the record inputs an earlier release already ran:
// nothing is left to do for them but release their payload and drop them.
func (r *ConversationRecord) LegacyProcessedInputs() []InputItem {
	done := map[string]bool{}
	for _, id := range r.ProcessedInputIDs {
		done[id] = true
	}
	var out []InputItem
	for _, in := range r.Inputs {
		if done[in.ID] {
			out = append(out, in)
		}
	}
	return out
}

// LegacyRunInputs returns the record inputs a legacy run (one dispatched with
// InflightRun.InputIDs and no task) consumed, for the run's own record.
func (r *ConversationRecord) LegacyRunInputs(ids []string) []InputItem {
	var out []InputItem
	for _, in := range r.Inputs {
		if slices.Contains(ids, in.ID) {
			out = append(out, in)
		}
	}
	return out
}

// MarkLegacyRunProcessed notes the inputs of the legacy run being reported as
// processed, so the sweep drops them rather than queueing them to run again.
func (r *ConversationRecord) MarkLegacyRunProcessed() {
	if r.Inflight == nil || len(r.Inflight.InputIDs) == 0 {
		return
	}
	all := slices.Concat(r.ProcessedInputIDs, r.Inflight.InputIDs)
	if len(all) > legacyProcessedBound {
		all = all[len(all)-legacyProcessedBound:]
	}
	r.ProcessedInputIDs = all
}

// DropLegacyInputs removes the named inputs from the record. With none left
// the processed ids guard nothing and go too.
func (r *ConversationRecord) DropLegacyInputs(ids map[string]bool) {
	r.Inputs = slices.DeleteFunc(r.Inputs, func(in InputItem) bool { return ids[in.ID] })
	if len(r.Inputs) == 0 && (r.Inflight == nil || len(r.Inflight.InputIDs) == 0) {
		r.Inputs = nil
		r.ProcessedInputIDs = nil
	}
}
