package kernel

import "time"

// ActivityEvent mirrors the manager's event shape. Kept as a local struct
// rather than importing the operator module: the console is a separate,
// dependency-free module, and the contract is the wire format, not a Go type.
type ActivityEvent struct {
	Cursor       string    `json:"cursor"`
	TS           time.Time `json:"ts"`
	Kind         string    `json:"kind"`
	From         *NodeRef  `json:"from,omitempty"`
	To           *NodeRef  `json:"to,omitempty"`
	Status       string    `json:"status"`
	Conversation string    `json:"conversation,omitempty"`
	Pipeline     string    `json:"pipeline,omitempty"`
	RunID        string    `json:"runId,omitempty"`
	OpID         string    `json:"opId,omitempty"`
	InputID      string    `json:"inputId,omitempty"`
	LatencyMs    int64     `json:"latencyMs,omitempty"`
	Code         string    `json:"code,omitempty"`
	Detail       string    `json:"detail,omitempty"`
	// Data is the hop's bounded facts — a model call's tokens, a tool call's
	// tool — passed through to the browser untouched.
	Data    map[string]string `json:"data,omitempty"`
	Adapter string            `json:"adapter,omitempty"`
}

// NodeRef names one graph node, in the manager's vocabulary — which is the
// topology graph's vocabulary, so an event is renderable as motion along an
// edge without translation.
type NodeRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// EdgeKey identifies one directed edge for rate and latency aggregation.
type EdgeKey struct {
	FromKind, FromName string
	ToKind, ToName     string
}

// Edge names the directed edge the event crossed; false when it names no pair.
func (e *ActivityEvent) Edge() (EdgeKey, bool) {
	if e.From == nil || e.To == nil {
		return EdgeKey{}, false
	}
	return EdgeKey{e.From.Kind, e.From.Name, e.To.Kind, e.To.Name}, true
}

// EdgeStat summarizes one edge over a window.
type EdgeStat struct {
	From   NodeRef `json:"from"`
	To     NodeRef `json:"to"`
	Events int     `json:"events"`
	Errors int     `json:"errors"`
	// RatePerMin is events per minute over the requested window — what drives
	// edge animation speed.
	RatePerMin float64 `json:"ratePerMin"`
	// P50LatencyMs / MaxLatencyMs are over the events that MEASURED a latency;
	// an edge whose hops carry none reports zero rather than inventing one.
	P50LatencyMs int64  `json:"p50LatencyMs,omitempty"`
	MaxLatencyMs int64  `json:"maxLatencyMs,omitempty"`
	LastTS       string `json:"lastTs,omitempty"`
	// Unconfirmed marks an edge whose traffic is manager-side INTENT with no
	// adapter delivery confirmation. Rendered as "sent, unconfirmed" — never as
	// success, because reporting is optional and an adapter that reports
	// nothing must not look like one that delivered.
	Unconfirmed bool `json:"unconfirmed"`
}

// StreamHealth describes the upstream link. It is shown rather than hidden: a
// stream that is down and a system that is idle look identical on a graph, and
// only one of them is a problem.
type StreamHealth struct {
	Connected bool   `json:"connected"`
	Cursor    string `json:"cursor,omitempty"`
	Events    int    `json:"events"`
	Resyncs   int    `json:"resyncs"`
	Error     string `json:"error,omitempty"`
	// LastGap is when history was most recently lost, and why.
	//
	// It rides on the HEALTH rather than on the stream because a gap outlives
	// the connection that reported it: the browser that matters is usually the
	// one opened AFTER something went wrong, and a live-only signal is invisible
	// to exactly that reader.
	LastGap *ActivityGap `json:"lastGap,omitempty"`
}

// ActivityGap describes lost history for a viewer.
type ActivityGap struct {
	TS     time.Time `json:"ts"`
	Detail string    `json:"detail,omitempty"`
}
