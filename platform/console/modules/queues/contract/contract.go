// Package contract is the queues module's plain data: the work queue, the
// delivery queue and the cooldowns, as the browser receives them. Another
// component may import it; nothing else of the module.
package contract

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"

// StuckReason classifies why a row is not moving. Each maps to a different fix,
// which is the only reason to distinguish them.
const (
	StuckNothingClaiming = "nothing-claiming"   // ops queued, no adapter polling
	StuckAdapterWedged   = "adapter-wedged"     // claimed and never completed
	StuckAtCeiling       = "at-runtime-ceiling" // capacity-bound, not broken
	StuckRuntimeHung     = "runtime-hung"       // inflight far beyond typical
)

// WorkRow is one conversation waiting on capacity or on its own serial lane.
type WorkRow struct {
	Conversation string `json:"conversation"`
	Title        string `json:"title,omitempty"`
	Pipeline     string `json:"pipeline,omitempty"`
	Phase        string `json:"phase,omitempty"`
	// Queued counts inputs not yet dispatched.
	Queued int `json:"queued"`
	// AgeSeconds is time since last activity (or creation) — how long this has
	// been waiting, which is the number that separates busy from stuck.
	AgeSeconds float64 `json:"ageSeconds"`
	// Inflight is set when a run is out; InflightAgeSeconds is how long.
	Inflight           string  `json:"inflight,omitempty"`
	InflightAgeSeconds float64 `json:"inflightAgeSeconds,omitempty"`
	Stuck              string  `json:"stuck,omitempty"`
}

// DeliveryRow is one adapter's outstanding ops.
type DeliveryRow struct {
	Adapter string `json:"adapter"`
	Queued  int    `json:"queued"`
	Claimed int    `json:"claimed"`

	OldestQueuedOpID       string  `json:"oldestQueuedOpId,omitempty"`
	OldestQueuedAgeSeconds float64 `json:"oldestQueuedAgeSeconds,omitempty"`
	OldestQueuedConv       string  `json:"oldestQueuedConversation,omitempty"`

	OldestClaimedOpID       string  `json:"oldestClaimedOpId,omitempty"`
	OldestClaimedAgeSeconds float64 `json:"oldestClaimedAgeSeconds,omitempty"`
	OldestClaimedConv       string  `json:"oldestClaimedConversation,omitempty"`

	Stuck string `json:"stuck,omitempty"`
	// AdapterHealth is the serving adapter's own Ready condition, so "nothing is
	// claiming" is immediately attributable to a pod that is down.
	AdapterHealth kernel.Health `json:"adapterHealth,omitempty"`
}

// Queues is GET /api/queues.
type Queues struct {
	Capacity struct {
		InUse   int `json:"inUse"`
		Max     int `json:"max"`
		Waiting int `json:"waiting"`
	} `json:"capacity"`
	// Members is the members pool's own sibling of Capacity, additive
	// (separate-member-slot-pool) — omitted only when /status itself is
	// unreachable, same as Capacity.
	Members *struct {
		InUse   int `json:"inUse"`
		Max     int `json:"max"`
		Waiting int `json:"waiting"`
	} `json:"members,omitempty"`
	Work     []WorkRow     `json:"work"`
	Delivery []DeliveryRow `json:"delivery"`
	// Cooldowns belong here and nowhere else: a suppressed signal lane looks
	// exactly like an idle one on a graph, and this is the view where "nothing
	// is arriving" needs distinguishing from "everything is being swallowed".
	Cooldowns []kernel.CooldownStat `json:"cooldowns"`
	Error     string                `json:"error,omitempty"`
}
