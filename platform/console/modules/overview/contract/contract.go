// Package contract is the overview module's plain data: the install at a glance
// and what is wrong with it, as the browser receives it. Another component may
// import it; nothing else of the module.
package contract

import "github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"

// WorkloadInfo is one Deployment as the overview renders it.
type WorkloadInfo struct {
	Name     string `json:"name"`
	Image    string `json:"image,omitempty"`
	Digest   string `json:"digest,omitempty"`
	Desired  int32  `json:"desired"`
	Ready    int32  `json:"ready"`
	Restarts int    `json:"restarts"`
	// Problem is the pod-level reason when one exists — CrashLoopBackOff,
	// ImagePullBackOff, Unschedulable. This is the fact that exists in no CR and
	// is the reason the console takes a pod read grant at all.
	Problem string `json:"problem,omitempty"`
}

// Problem is one thing wrong right now.
type Problem struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	Since   string `json:"since,omitempty"`
	// Source distinguishes a condition a RECONCILER wrote from a finding the
	// CONSOLE derived by cross-referencing. The two carry different authority
	// and must never be presented as the same thing.
	Source string `json:"source"`
}

// Problem sources.
const (
	SourceReported = "reported" // a condition on the object
	SourceDerived  = "derived"  // the console's own cross-reference
	SourcePod      = "pod"      // kubelet-reported workload state
)

// Overview is GET /api/overview.
type Overview struct {
	Namespace string `json:"namespace"`
	// Manager is what the manager reports about itself — version, leader, and
	// its capacity ceiling. Absent (with Error set) when /status is unreachable,
	// which is itself worth showing.
	Manager      *kernel.ManagerStatus `json:"manager,omitempty"`
	ManagerError string                `json:"managerError,omitempty"`
	Stream       kernel.StreamHealth   `json:"stream"`

	Workloads []WorkloadInfo `json:"workloads"`
	Runtimes  []RuntimeInfo  `json:"runtimes"`
	Adapters  []AdapterInfo  `json:"adapters"`

	Counts   map[string]int  `json:"counts"`
	Synced   map[string]bool `json:"synced"`
	Problems []Problem       `json:"problems"`
	// Unavailable names a module this answer could not read because it is not
	// composed: the rollup then lacks what that module derives, and says so.
	Unavailable []string `json:"unavailable,omitempty"`
}

// RuntimeInfo is one AgentRuntime's image — the version an agent actually runs.
type RuntimeInfo struct {
	Name  string `json:"name"`
	Image string `json:"image,omitempty"`
}

// AdapterInfo is one adapter CR, either kind.
type AdapterInfo struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Image is empty for an EXTERNALLY SERVED signal adapter — it owns no
	// workload, which is a configuration rather than a missing field.
	Image    string        `json:"image,omitempty"`
	ServedBy string        `json:"servedBy,omitempty"`
	Health   kernel.Health `json:"health"`
	Reason   string        `json:"reason,omitempty"`
	Serves   int           `json:"serves"`
}

// Sample is one point of a range query.
type Sample struct {
	TS    float64 `json:"ts"`
	Value float64 `json:"value"`
}

// Series is one labelled time series.
type Series struct {
	Labels map[string]string `json:"labels"`
	Points []Sample          `json:"points"`
}

// Charts is GET /api/overview/charts: what the metrics backend can answer, so
// the UI renders only charts that exist rather than discovering 404s.
type Charts struct {
	Available bool     `json:"available"`
	Charts    []string `json:"charts"`
	// LiveWindowSeconds tells the UI where live detail stops and aggregates
	// begin.
	LiveWindowSeconds int `json:"liveWindowSeconds"`
}

// History is GET /api/overview/charts/{chart}: one named chart over a window.
type History struct {
	Chart         string   `json:"chart"`
	WindowSeconds float64  `json:"windowSeconds"`
	Series        []Series `json:"series"`
	// Aggregate is stated in the payload so a view cannot forget to say it:
	// these are rates and percentiles, and no point identifies a conversation.
	Aggregate bool `json:"aggregate"`
	Available bool `json:"available"`
}
