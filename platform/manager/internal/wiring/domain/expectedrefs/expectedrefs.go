// Package expectedrefs holds the rule that names every Secret and ConfigMap a
// conversation's runtime pod will resolve in the conversations namespace
// (split-conversation-namespace decision 5).
//
// NAMING A REFERENCE IS NOT READING ONE. The manager reads no Secret and
// holds no `secrets` verb, so every name here is derived from the referencing
// CRs alone — a pointer for an adopter to check against, never a verification
// that any of them exist. A missing one still fails at the pod, in the
// kubelet's own words; this just says where to look first.
//
// The caller reads the CRs and states what they name as plain data; this
// package never sees a CRD type or a client.
package expectedrefs

import (
	"fmt"
	"sort"
	"strings"
)

// Condition names the condition a conversation carries for these references.
// Set only when a conversation names at least one, the same restraint
// ToolingResolved takes — a conversation resolving nothing carries no
// condition rather than a standing "nothing to see here".
const Condition = "ExpectedReferences"

// ReasonNamed is the one reason Condition is ever set with.
const ReasonNamed = "Named"

// EnvRef is what one env var's valueFrom names. Both are empty for a literal
// value or for a reference that is neither a Secret nor a ConfigMap key.
type EnvRef struct {
	Secret    string
	ConfigMap string
}

// Sources is everything the CRs name:
//
//   - RepoAuthSecret: the profile's repository auth (the ssh key or the https
//     token)
//   - Env: each env list whose valueFrom may name one — the profile's, the
//     runtime's (where a model credential arrives; there is no dedicated
//     field for it) and the MCP servers' (already compiled to env vars)
//   - RawConfigMap / RawSecret: a hand-written mcp.json mounted directly
//
// Image pull secrets are not named: no CRD in this API carries a reference to
// one today.
type Sources struct {
	RepoAuthSecret string
	Env            [][]EnvRef
	RawConfigMap   string
	RawSecret      string
}

// Collect returns the Secret and ConfigMap names the sources name, each set
// sorted and deduplicated.
func Collect(src Sources) (secrets, configMaps []string) {
	secretSet := map[string]bool{src.RepoAuthSecret: true, src.RawSecret: true}
	configMapSet := map[string]bool{src.RawConfigMap: true}
	for _, refs := range src.Env {
		for _, ref := range refs {
			secretSet[ref.Secret] = true
			configMapSet[ref.ConfigMap] = true
		}
	}
	delete(secretSet, "")
	delete(configMapSet, "")
	return sortedNames(secretSet), sortedNames(configMapSet)
}

func sortedNames(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Message is the condition message naming the references and the namespace
// they are expected in, or ok=false when there is nothing to name.
func Message(conversationsNamespace string, secrets, configMaps []string) (message string, ok bool) {
	if len(secrets) == 0 && len(configMaps) == 0 {
		return "", false
	}
	var parts []string
	if len(secrets) > 0 {
		parts = append(parts, "secrets: "+strings.Join(secrets, ", "))
	}
	if len(configMaps) > 0 {
		parts = append(parts, "configmaps: "+strings.Join(configMaps, ", "))
	}
	return fmt.Sprintf("expected in the conversations namespace %q (not read, not verified): %s",
		conversationsNamespace, strings.Join(parts, "; ")), true
}
