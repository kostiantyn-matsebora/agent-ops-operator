// Package contract is what the runtimes module answers to the modules around
// it: which execution backend a conversation resolves to, what a new
// conversation freezes out of its capability's wiring, and the runtime pod a
// conversation runs in. It carries plain data — no ConversationRecord, no CRD
// type, no live object (manager-modulith design D4).
//
// The module owns no state-store record: it builds pods FOR conversations. A
// caller names a conversation by its ID, the identity every system reference
// holds, and the module reads what it needs behind the query. The pod comes
// back as its serialized manifest, so no Kubernetes type crosses the boundary;
// the caller stamps the namespace and the owner reference it alone knows.
//
// What a pod, a pod's labels and the claim names are CALLED is the kernel's:
// kernel.PodName, kernel.LabelApp and kernel.PipelineClaimName, which are read
// by modules that never ask this one for a pod.
package contract

// ResolveRuntime asks which execution backend a conversation runs on. One
// resolution rule serves the reconciler that builds pods and the dispatch path
// that asks whether continuity is possible here; the two must never answer
// differently.
type ResolveRuntime struct {
	// ConversationID is the conversation's ID, never its Name.
	ConversationID string `json:"conversationId"`
}

// Backend is the execution backend a conversation resolved to: the pod's
// configuration, and the facts about it that callers other than the pod builder
// need.
type Backend struct {
	Image          string `json:"image,omitempty"`
	ServiceAccount string `json:"serviceAccount,omitempty"`
	ControlURL     string `json:"controlUrl,omitempty"`
	IdleTTLMinutes int    `json:"idleTtlMinutes,omitempty"`
	// ContextClaim and WorkspaceClaim are the resolved persistence claims; empty
	// means ephemeral.
	ContextClaim   string `json:"contextClaim,omitempty"`
	WorkspaceClaim string `json:"workspaceClaim,omitempty"`
	// ContextStorage is where the runtime keeps conversation context: "volume",
	// "external", "none", or empty for the bootstrap fallback.
	ContextStorage string `json:"contextStorage,omitempty"`
	// ContinuityPossible reports whether a run on this backend can continue the
	// last one's context at all.
	ContinuityPossible bool `json:"continuityPossible"`
	// ContextSync and EgressMediation report that the runtime declares them.
	ContextSync     bool `json:"contextSync,omitempty"`
	EgressMediation bool `json:"egressMediation,omitempty"`
	// ActingCoordinator is the Coordinator a member conversation acts for, "" for
	// a conversation that is a Coordinator's own root or acts for none.
	ActingCoordinator string `json:"actingCoordinator,omitempty"`
}

// PersistenceBinding is what one volume of a route declares: an existing claim
// to mount as named, or a PersistentVolume the manager renders a claim on.
type PersistenceBinding struct {
	ClaimName  string `json:"claimName,omitempty"`
	VolumeName string `json:"volumeName,omitempty"`
}

// SnapshotExecution resolves a capability's execution wiring into what a new
// conversation freezes. The caller resolves the capability first and hands over
// its execution fields; Pipeline is the ROUTE's name, because persistence
// claims are named after the route and never the capability.
type SnapshotExecution struct {
	Pipeline           string              `json:"pipeline,omitempty"`
	RuntimeRef         string              `json:"runtimeRef,omitempty"`
	ProfileName        string              `json:"profileName,omitempty"`
	ServiceAccountName string              `json:"serviceAccountName,omitempty"`
	Context            *PersistenceBinding `json:"context,omitempty"`
	Workspace          *PersistenceBinding `json:"workspace,omitempty"`
}

// ExecutionSnapshot is what a new conversation freezes: the runtime NAME (empty
// for the bootstrap config), the service account ONLY where the capability named
// one, and the claim each volume resolved to.
type ExecutionSnapshot struct {
	RuntimeRef         string `json:"runtimeRef,omitempty"`
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	ContextClaim       string `json:"contextClaim,omitempty"`
	WorkspaceClaim     string `json:"workspaceClaim,omitempty"`
}

// BuildPod asks for the runtime pod of a conversation, from the conversation's
// own snapshot plus its AgentProfile and the MCP configs its wiring bound.
type BuildPod struct {
	ConversationID string `json:"conversationId"`
	// MCPConfigMap names the conversation-owned ConfigMap holding the compiled
	// mcp.json. Empty when a raw config is mounted directly.
	MCPConfigMap string `json:"mcpConfigMap,omitempty"`
	// ContextLost starts the pod WITHOUT its context volume: the conversation
	// exhausted its start retries against a storage fault and now answers, and
	// says it lost its memory.
	ContextLost bool `json:"contextLost,omitempty"`
}

// PodBuilt answers a BuildPod.
type PodBuilt struct {
	// Manifest is the pod, JSON-serialized. Its namespace and owner reference
	// are the caller's to set.
	Manifest []byte `json:"manifest"`
	// Name is the pod's name (kernel.PodName of the conversation).
	Name string `json:"name"`
	// Backend is what the pod was built against.
	Backend Backend `json:"backend"`
	// Mediation is what egress mediation covers, present only for a conversation
	// whose runtime declares it.
	Mediation *Mediation `json:"mediation,omitempty"`
}

// Mediation is what egress mediation actually covers for one conversation.
type Mediation struct {
	Enforced bool   `json:"enforced"`
	Reason   string `json:"reason"`
	Message  string `json:"message"`
}
