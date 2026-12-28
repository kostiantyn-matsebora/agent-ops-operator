package kernel

// QueueStat is one adapter's outstanding-op picture. The IDENTITIES live here
// rather than in a metric label: metrics answer "how deep, how old", this
// answers "which one".
type QueueStat struct {
	Adapter                 string  `json:"adapter"`
	Queued                  int     `json:"queued"`
	Claimed                 int     `json:"claimed"`
	OldestQueuedOpID        string  `json:"oldestQueuedOpId,omitempty"`
	OldestQueuedAgeSeconds  float64 `json:"oldestQueuedAgeSeconds,omitempty"`
	OldestQueuedConv        string  `json:"oldestQueuedConversation,omitempty"`
	OldestClaimedOpID       string  `json:"oldestClaimedOpId,omitempty"`
	OldestClaimedAgeSeconds float64 `json:"oldestClaimedAgeSeconds,omitempty"`
	OldestClaimedConv       string  `json:"oldestClaimedConversation,omitempty"`
}

// CooldownStat reports a suppressed signal lane. A suppressed lane looks exactly
// like an idle one on a graph, which is the whole reason it is reported.
type CooldownStat struct {
	Source        string  `json:"source"`
	Suppressed    int     `json:"suppressed"`
	WindowSeconds float64 `json:"windowSeconds"`
}

// ManagerStatus is GET /status.
type ManagerStatus struct {
	Version      string `json:"version,omitempty"`
	Leader       string `json:"leader,omitempty"`
	Now          string `json:"now,omitempty"`
	RuntimeSlots struct {
		InUse   int `json:"inUse"`
		Max     int `json:"max"`
		Waiting int `json:"waiting"`
	} `json:"runtimeSlots"`
	// MemberSlots is the members pool's own sibling of RuntimeSlots, additive
	// (separate-member-slot-pool design D-6) — a Coordinator member, `causedBy`
	// set, draws from its own independent ceiling, never RuntimeSlots'.
	MemberSlots struct {
		InUse   int `json:"inUse"`
		Max     int `json:"max"`
		Waiting int `json:"waiting"`
	} `json:"members"`
	Queues    []QueueStat    `json:"queues"`
	Cooldowns []CooldownStat `json:"cooldowns"`
	// StorageOutage is present while context storage is being treated as
	// unavailable install-wide. It is the answer to "why is nothing running"
	// that RuntimeSlots alone cannot give: a queue that has stopped moving is
	// either full or storage-blocked, and those demand opposite responses.
	StorageOutage *StorageOutage `json:"storageOutage,omitempty"`
}

// StorageOutage reports an install-wide context-storage outage.
type StorageOutage struct {
	Since      string  `json:"since,omitempty"`
	ForSeconds float64 `json:"forSeconds"`
}

// ResolvedCapabilities is GET /pipelines/{name}/resolved — what an agent routed
// by this pipeline may actually reach. Rendered VERBATIM: the console must not
// recompute composition, because a second implementation would eventually
// disagree with the one that runs, and the console's entire claim is that it
// cannot disagree with the system.
type ResolvedCapabilities struct {
	Pipeline     string   `json:"pipeline"`
	Profile      string   `json:"profile"`
	Runtime      string   `json:"runtime,omitempty"`
	AllowedTools []string `json:"allowedTools"`
	ToolsMode    string   `json:"toolsMode"`
	Toolsets     []string `json:"toolsets"`
	MCPConfigs   []string `json:"mcpConfigs"`
	MCPServers   []string `json:"mcpServers"`
	Unresolved   []string `json:"unresolved,omitempty"`
}
