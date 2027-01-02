package kernel

// TraceEvent mirrors the manager's wire shape for one line of a run's live
// trace (docs/contracts/channel-adapter.md's GET /channel/trace/stream),
// forwarded byte for byte from the runtime that emitted it
// (lib/workclient's own TraceEvent, MGR-16). Kept as a local struct for the
// same reason ActivityEvent is: the console is a separate, dependency-free
// module, and the wire format is the contract, not a shared Go type.
type TraceEvent struct {
	Convo      string `json:"convo"`
	RunID      string `json:"runId"`
	Seq        int64  `json:"seq"`
	Kind       string `json:"kind"`
	Text       string `json:"text,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	Output     string `json:"output,omitempty"`
	Success    *bool  `json:"success,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}
