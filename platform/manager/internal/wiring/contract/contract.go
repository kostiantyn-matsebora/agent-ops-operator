// Package contract is what the wiring module accepts and returns: the
// commands its reconcilers send, the query the console asks, and their
// results. It is the only package another module imports, and it carries
// plain data — no CRD type, no client (manager-modulith design D4).
package contract

import "time"

// ReconcilePipeline reconciles one Pipeline by its key: it validates the
// wiring, renders a bound claim and sets the Ready condition.
type ReconcilePipeline struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ReconcileAgentCapability reconciles one AgentCapability by its key: it
// validates the capability's own references and sets the Ready condition.
type ReconcileAgentCapability struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ReconcileResult is what a reconcile command answers: when to look again.
// The zero value is "done until something changes".
type ReconcileResult struct {
	RequeueAfter time.Duration `json:"requeueAfter,omitempty"`
}

// PipelineResolvedQuery asks what one Pipeline's wiring resolves to.
type PipelineResolvedQuery struct {
	Name string `json:"name"`
}

// PipelineResolved is what an agent routed by a Pipeline may actually reach.
//
// AllowedTools is the WIRING's half of the allowlist. The runtime composes it
// with the agent definition's own `tools:` per Mode — that composition needs
// the repository checked out, which only the runtime has — so this is
// reported for what it is rather than as a final answer the manager cannot
// produce.
type PipelineResolved struct {
	Pipeline string `json:"pipeline"`
	Profile  string `json:"profile"`
	Runtime  string `json:"runtime,omitempty"`

	// AllowedTools is composed in ref order, concatenated with dedup. An empty
	// binding reports an EMPTY list, never a fallback: a pipeline that grants no
	// tools is a configuration, and inventing a default here would silently
	// widen it.
	AllowedTools []string `json:"allowedTools"`
	ToolsMode    string   `json:"toolsMode"`
	Toolsets     []string `json:"toolsets"`

	MCPConfigs []string `json:"mcpConfigs"`
	// MCPServers are the server keys after the later-wins overlay.
	MCPServers []string `json:"mcpServers"`

	// Unresolved names refs that resolve to nothing. Reported rather than
	// silently skipped: a missing toolset is why an agent cannot do the thing
	// its wiring says it can.
	Unresolved []string `json:"unresolved,omitempty"`
}

// Claimant kinds, the two wiring kinds that claim a signal source.
const (
	ClaimantPipeline    = "Pipeline"
	ClaimantCoordinator = "Coordinator"
)

// Claimant is a Pipeline or Coordinator as the signals module sees it: which
// kind, its name, and the profile answering for it.
type Claimant struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Profile string `json:"profile,omitempty"`
}

// ResolveClaimants asks which Ready Pipelines and Coordinators claim a signal
// source, Pipelines first, each half in its stable order.
type ResolveClaimants struct {
	Source string `json:"source"`
}

// Claimants answers a ResolveClaimants.
type Claimants struct {
	Items []Claimant `json:"items"`
}

// ResolveClaimant reads one claimant. With Kind empty it is an addressed name,
// looked up as a Pipeline then a Coordinator: a plain read by name, no claim
// check and no Ready check. With Kind set it reads that kind alone.
type ResolveClaimant struct {
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
}

// ResolvedClaimant answers a ResolveClaimant. Found is false when neither
// exists — the consumer's Skipped condition.
type ResolvedClaimant struct {
	Found    bool     `json:"found"`
	Claimant Claimant `json:"claimant,omitempty"`
}

// ParseAddressing asks how a chat text reads as the addressed form
// `/<pipeline> <task>`. The parse is a pure rule over plain text; what the
// words then MEAN (a listing, /close, a task) is the asker's.
type ParseAddressing struct {
	Text string `json:"text"`
}

// Addressing answers a ParseAddressing. Parsed is false for text that is not a
// command; Pipeline is the first word (a name, or a command such as `close`)
// and Rest the text after it, trimmed.
type Addressing struct {
	Parsed   bool   `json:"parsed"`
	Pipeline string `json:"pipeline,omitempty"`
	Rest     string `json:"rest,omitempty"`
}

// EnvRef is what one environment variable's valueFrom names: a Secret, a
// ConfigMap, or neither.
type EnvRef struct {
	Secret    string `json:"secret,omitempty"`
	ConfigMap string `json:"configMap,omitempty"`
}

// ExpectedRefs asks which Secrets and ConfigMaps a pod about to be built will
// ask the kubelet to resolve, and how to say so on the conversation. It names
// them from the specs alone: no Secret or ConfigMap is read.
type ExpectedRefs struct {
	// ConversationsNamespace is where the kubelet will look for them.
	ConversationsNamespace string `json:"conversationsNamespace"`
	// RepoAuthSecret is the Secret a single-repository profile authenticates with.
	RepoAuthSecret string `json:"repoAuthSecret,omitempty"`
	// Env holds one list per source of environment: the profile's, the
	// runtime's and the compiled MCP config's.
	Env [][]EnvRef `json:"env,omitempty"`
	// RawConfigMap and RawSecret name a raw MCP config mounted directly.
	RawConfigMap string `json:"rawConfigMap,omitempty"`
	RawSecret    string `json:"rawSecret,omitempty"`
}

// ExpectedRefsNamed answers an ExpectedRefs. Present is false when the pod
// references nothing, so no condition is to be written.
type ExpectedRefsNamed struct {
	Present bool   `json:"present"`
	Message string `json:"message,omitempty"`
}

// The condition ExpectedRefs's message is written under on a conversation.
const (
	ConditionExpectedReferences = "ExpectedReferences"
	ReasonReferencesNamed       = "Named"
)
