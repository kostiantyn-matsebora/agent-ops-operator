package contract

// MoveRuleName names the rule behind the one manager-origin input that exists
// today (conversation-provenance): the corrective input a Coordinator root
// receives after a successful turn that made no move. It is the input's
// `origin.name`, so a reader of `status.runs[].inputs[]` sees which rule wrote
// it.
const MoveRuleName = "move-per-turn"

// MoveInputID is the stable id of the corrective input one run's miss appends,
// so a repeated `/work/done` for the same run appends it once.
func MoveInputID(conversation, runID string) string {
	return MoveRuleName + ":" + conversation + ":" + runID
}
