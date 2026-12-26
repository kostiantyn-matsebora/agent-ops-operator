package kernel

import (
	"strconv"
	"strings"
)

// The one API group the console reads, and its version.
const (
	APIGroup   = "agentops.dev"
	APIVersion = "v1alpha1"
)

// Resource plurals: the Kubernetes API's name for each kind the console reads,
// and the kind string its own JSON carries.
const (
	KindAgentCapabilities = "agentcapabilities"
	KindAgentProfiles     = "agentprofiles"
	KindAgentRuntimes     = "agentruntimes"
	KindChannels          = "channels"
	KindChannelAdapters   = "channeladapters"
	KindConversations     = "conversations"
	KindCoordinators      = "coordinators"
	KindMCPConfigs        = "mcpconfigs"
	KindMCPToolsets       = "mcptoolsets"
	KindPipelines         = "pipelines"
	KindSignalAdapters    = "signaladapters"
	KindSignals           = "signals"
	KindSignalSources     = "signalsources"
	KindCronJobs          = "cronjobs"
	KindDeployments       = "deployments"
	KindPods              = "pods"
)

// GroupVersions locates a resource plural in the API. Everything not listed is
// an agentops.dev custom resource — the console's own group is the default
// precisely because it is nearly everything the console reads.
var GroupVersions = map[string]struct{ Group, Version string }{ //nolint:gochecknoglobals // read-only kind inventory
	KindCronJobs:    {"batch", "v1"},
	KindDeployments: {"apps", "v1"},
	KindPods:        {"", "v1"}, // core group: /api/v1, no /apis prefix
}

// Singular renders a plural resource name for display.
var Singular = map[string]string{ //nolint:gochecknoglobals // read-only kind inventory
	KindAgentCapabilities: "AgentCapability",
	KindAgentProfiles:     "AgentProfile",
	KindAgentRuntimes:     "AgentRuntime",
	KindChannels:          "Channel",
	KindChannelAdapters:   "ChannelAdapter",
	KindConversations:     "Conversation",
	KindCoordinators:      "Coordinator",
	KindMCPConfigs:        "MCPConfig",
	KindMCPToolsets:       "MCPToolset",
	KindPipelines:         "Pipeline",
	KindSignalAdapters:    "SignalAdapter",
	KindSignals:           "Signal",
	KindSignalSources:     "SignalSource",
	KindCronJobs:          "CronJob",
	KindDeployments:       "Deployment",
	KindPods:              "Pod",
}

// IsAgentOpsKind reports whether a plural is one of ours: the install kinds are
// facts about the deployment, not objects a user wires.
func IsAgentOpsKind(kind string) bool {
	_, isInstall := GroupVersions[kind]
	return !isInstall
}

// APIVersionOf is the apiVersion a kind is served under.
func APIVersionOf(kind string) string {
	if gv, ok := GroupVersions[kind]; ok {
		return strings.TrimPrefix(gv.Group+"/", "/") + gv.Version
	}
	return APIGroup + "/" + APIVersion
}

// Plural renders "1 source" or "2 sources".
func Plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}
