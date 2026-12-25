// Package capability holds the pure rules of a capability's wiring: which of
// the references it names are missing, and what readiness follows. It knows
// no client and no CRD type — a caller states WHAT the capability names and
// HOW to ask whether one exists, so the Pipeline and AgentCapability
// reconcilers can never drift on what "the capability's refs resolve" means.
package capability

import "strings"

// Kind is the kind of object a reference names. Its string is the prefix of
// the reference's spelling in a Ready message ("agentprofile/<name>").
type Kind string

// The kinds a capability's references name.
const (
	Profile   Kind = "agentprofile"
	Runtime   Kind = "agentruntime"
	Toolset   Kind = "mcptoolset"
	MCPConfig Kind = "mcpconfig"
)

// Refs is every reference an AgentCapabilitySpec names, by object name. An
// empty Profile or Runtime means the capability names none.
//
// Whether a capability without a profile is valid depends on the EMBEDDING
// kind (a Pipeline fails Ready naming neither capabilityRef nor profileRef),
// so an absent profile is not a miss here.
type Refs struct {
	Profile    string
	Runtime    string
	Toolsets   []string
	MCPConfigs []string
}

// Exists answers whether the named object of a kind exists.
type Exists func(kind Kind, name string) bool

// Missing returns one string per reference that does not exist, in the order
// profile, runtime, toolsets, mcpConfigs. A runtime is checked only when
// NAMED: absent, it resolves to the AgentRuntime called "default" through the
// runtime's own precedence chain — not a miss, and probing for "default" here
// would validate a name the capability never wrote.
func Missing(refs Refs, exists Exists) []string {
	var missing []string
	check := func(kind Kind, name string) {
		if !exists(kind, name) {
			missing = append(missing, string(kind)+"/"+name)
		}
	}
	if refs.Profile != "" {
		check(Profile, refs.Profile)
	}
	if refs.Runtime != "" {
		check(Runtime, refs.Runtime)
	}
	for _, name := range refs.Toolsets {
		check(Toolset, name)
	}
	for _, name := range refs.MCPConfigs {
		check(MCPConfig, name)
	}
	return missing
}

// Reasons a Ready condition carries.
const (
	ReasonWiringValid       = "WiringValid"
	ReasonMissingReferences = "MissingReferences"
)

// Verdict is the Ready condition a holder's wiring earns.
type Verdict struct {
	Ready   bool
	Reason  string
	Message string
}

// Judge turns the unresolved references into the Ready verdict: ready when
// none is missing, else not ready naming each.
func Judge(missing []string) Verdict {
	if len(missing) == 0 {
		return Verdict{Ready: true, Reason: ReasonWiringValid}
	}
	return Verdict{
		Reason:  ReasonMissingReferences,
		Message: "unresolved references: " + strings.Join(missing, ", "),
	}
}

// DefaultRuntime is the AgentRuntime a capability runs on when nothing names
// one — the bottom of the runtime precedence chain.
const DefaultRuntime = "default"

// RuntimeName answers what a capability would run on: its own runtimeRef,
// then its profile's DEPRECATED one (one release), then the default. Empty
// arguments mean "not named".
func RuntimeName(capabilityRuntime, profileRuntime string) string {
	if capabilityRuntime != "" {
		return capabilityRuntime
	}
	if profileRuntime != "" {
		return profileRuntime
	}
	return DefaultRuntime
}
