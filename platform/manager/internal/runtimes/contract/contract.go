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

import "time"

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
	// EnvRefs are the Secrets and ConfigMaps the runtime's own environment names
	// through valueFrom: what the pod will ask the kubelet to resolve.
	EnvRefs []EnvRef `json:"envRefs,omitempty"`
}

// EnvRef is what one environment variable's valueFrom names: a Secret, a
// ConfigMap, or neither.
type EnvRef struct {
	Secret    string `json:"secret,omitempty"`
	ConfigMap string `json:"configMap,omitempty"`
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

// The start rules' names and bounds, spelled once: the conversations module
// writes the RuntimeStarted condition with them and reads them back.
const (
	// ReasonStarted is the RuntimeStarted reason of a pod that got going.
	ReasonStarted = "Started"
	// ReasonVolumeUnavailable is the reason of a pod stuck on its context
	// volume, the one start failure attributable to storage.
	ReasonVolumeUnavailable = "VolumeUnavailable"
	// ReasonUnschedulable is the reason of a pod no node would take.
	ReasonUnschedulable = "Unschedulable"
	// ReasonImageUnavailable is the reason of a pod whose image could not be
	// pulled.
	ReasonImageUnavailable = "ImageUnavailable"
	// ReasonInitContainerFailed is the reason of a pod whose init container
	// exited non-zero before the agent ever ran.
	ReasonInitContainerFailed = "InitContainerFailed"
	// ConditionEgressMediated is the condition a mediated conversation carries.
	ConditionEgressMediated = "EgressMediated"
	// DefaultStartDeadline is how long a runtime pod may sit without reaching
	// Running before it is reaped.
	DefaultStartDeadline = 10 * time.Minute
)

// CompileBound asks for the MCPConfigs a conversation's wiring bound, compiled
// into one mcp.json in ref order. No binding compiles to an empty document.
type CompileBound struct {
	// MCPConfigs names the bound configs, in order.
	MCPConfigs []string `json:"mcpConfigs,omitempty"`
}

// The ways a compile can be refused beside an error: the binding is wrong, not
// the read.
const (
	// ConflictRawNotExclusive: a hand-written mcp.json bound beside other
	// configs, which it cannot be composed with.
	ConflictRawNotExclusive = "RawConfigNotExclusive"
)

// CompiledMCP answers a CompileBound.
type CompiledMCP struct {
	// JSON is the rendered mcp.json, empty when a raw config is mounted.
	JSON string `json:"json,omitempty"`
	// EnvRefs are what the compiled secret-backed values name.
	EnvRefs []EnvRef `json:"envRefs,omitempty"`
	// RawConfigMap and RawSecret name a raw config mounted directly.
	RawConfigMap string `json:"rawConfigMap,omitempty"`
	RawSecret    string `json:"rawSecret,omitempty"`
	// Conflict is one of the Conflict* constants when the binding itself is
	// refused; Message says why.
	Conflict string `json:"conflict,omitempty"`
	Message  string `json:"message,omitempty"`
}

// ClassifyPod reads a runtime pod's own status. Pod is the serialized pod, as
// PodBuilt.Manifest is; Deadline and Now are the start rule's clock.
type ClassifyPod struct {
	Pod      []byte        `json:"pod"`
	Deadline time.Duration `json:"deadline"`
	Now      time.Time     `json:"now"`
}

// StartFailure is what a stuck pod says about itself, quoted rather than
// diagnosed.
type StartFailure struct {
	Reason  string `json:"reason"`
	Message string `json:"message,omitempty"`
	// Storage reports the failure is attributable to context storage and may
	// count toward treating storage as an outage.
	Storage bool `json:"storage,omitempty"`
}

// PodClassification answers a ClassifyPod.
type PodClassification struct {
	// Started: the pod got far enough that the start deadline no longer applies.
	Started bool `json:"started"`
	// Overdue: a pod that has not started is past its deadline.
	Overdue bool `json:"overdue"`
	// WorkerEverRan: the agent container reached Running at least once.
	WorkerEverRan bool `json:"workerEverRan"`
	// Failure is why the pod has not started.
	Failure StartFailure `json:"failure"`
}

// StartBackoff asks how long a conversation waits before its next runtime pod
// after Failures consecutive start failures.
type StartBackoff struct {
	Failures int32 `json:"failures"`
}

// StartBackoffWait answers a StartBackoff.
type StartBackoffWait struct {
	Wait time.Duration `json:"wait"`
}

// ReleaseIfDraining releases a conversation's idle runtime pod from a node that
// is going down. Pod is the serialized pod; the module reads the conversation
// itself.
type ReleaseIfDraining struct {
	Conversation string `json:"conversation"`
	Pod          []byte `json:"pod"`
}

// DrainReleased answers a ReleaseIfDraining.
type DrainReleased struct {
	Released bool `json:"released"`
}
