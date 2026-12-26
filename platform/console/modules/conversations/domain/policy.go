package domain

import (
	"sort"
	"strings"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// Reasons a console action is refused. Each names the FIX rather than the failure.
const (
	// NotJoinedReason: reach is bounded by the threads this console holds, and
	// the binding that would extend it is the pipeline's channels[].
	NotJoinedReason = "the console holds no thread on this conversation — " +
		"add the console channel to its pipeline's channels[] to join it"
	// NoCommandReason names the one command-layer precondition this console
	// cannot satisfy on its own: the chart projects commandToken, and until that
	// copy lands every command action is unavailable rather than erroring.
	NoCommandReason = "this console holds no command credential yet — " +
		"commands are unavailable until the chart's commandAuth credential reaches it"
	// NoSuchConversation is the refusal for a name the cache does not hold.
	NoSuchConversation = "no such conversation"
)

// PhaseClosed is the phase of a conversation that ended but still exists.
const PhaseClosed = "Closed"

// IsPhase reports whether the conversation's phase is name, ignoring case.
func IsPhase(obj *kernel.Object, name string) bool {
	return strings.EqualFold(kernel.ConversationView(obj).Status.Phase, name)
}

// CloseRefusal decides, from cached state alone, whether a close may be sent. A
// refusal is a skip with the reason; the client supplies names and a flag and
// nothing else, so it never authors its own authorization.
func CloseRefusal(obj *kernel.Object, includeWorking bool) (reason string, refused bool) { //nolint:revive // moved from the root package by console-modular-architecture, which the ratchet reads as new lines
	if parent := MemberParent(obj); parent != "" {
		return "this is a member invoked by " + parent + " — close " + parent + " instead", true
	}
	if obj.Metadata.DeletionTimestamp != "" {
		return "already closing", true
	}
	if !includeWorking && IsPhase(obj, "Working") {
		return "working — closing it would abandon the run in progress", true
	}
	return "", false
}

// DeleteRefusal decides whether a delete may be sent. A conversation that is not
// already Closed is SKIPPED, never closed on the way through: a close-then-delete
// batch would do the irreversible thing to conversations still working.
func DeleteRefusal(obj *kernel.Object) (reason string, refused bool) {
	if parent := MemberParent(obj); parent != "" {
		return "this is a member invoked by " + parent + " — delete " + parent + " instead", true
	}
	if obj.Metadata.DeletionTimestamp != "" {
		return "already deleting", true
	}
	if !IsPhase(obj, PhaseClosed) {
		return "close it first — deleting removes its recorded answers, which is not something to do to a live conversation", true
	}
	return "", false
}

// JoinHint explains why a conversation has no composer and what to change. The
// console never edits a Pipeline; showing the edit is the answer.
func JoinHint(s contract.Summary, consoleChannel, adapterName string) map[string]string {
	if consoleChannel == "" {
		return map[string]string{
			"reason": "this console serves no Channel, so it can hold no thread",
			"fix":    "create a Channel with spec.adapter: " + adapterName,
		}
	}
	if s.Coordinator != "" {
		return map[string]string{
			"reason": "this console channel is not in the Coordinator's channelRefs, so no console thread was bound for this root",
			"fix":    "add " + consoleChannel + " to the channelRefs of the Coordinator " + s.Coordinator,
			"note":   "this affects NEW roots only — channels are snapshotted at creation",
		}
	}
	if s.Pipeline == "" {
		return map[string]string{
			"reason": "this conversation is not attributable to a pipeline (its bindings match none, or match several), " +
				"so there is no single wiring to patch",
			"fix": "add " + consoleChannel + " to the channelRefs of the Pipeline that originated it",
		}
	}
	return map[string]string{
		"reason": "the console Channel is not in this conversation's pipeline, so no console thread was created",
		"fix": "kubectl patch pipeline " + s.Pipeline + " --type=json -p " +
			`'[{"op":"add","path":"/spec/channelRefs/-","value":{"name":"` + consoleChannel + `"}}]'`,
		"note": "this affects NEW conversations only — bindings are materialized at creation",
	}
}

// OriginationSourceOf describes the SignalSource the console originates from:
// whether it is claimed and by whom. A source is SHAREABLE, so every server is
// collected; the profile is filled only when ONE pipeline serves it, since with
// several a bare message is refused as ambiguous.
func OriginationSourceOf(name string, source *kernel.Object, pipelines []*kernel.Object) contract.OriginationSource {
	src := contract.OriginationSource{Name: name}
	if source != nil {
		if c := source.Condition("Wired"); c != nil {
			src.Wired = c.Status == "True"
			src.Reason, src.Message = c.Reason, c.Message
		}
	} else {
		src.Reason = "NotFound"
		src.Message = "SignalSource " + name + " does not exist"
	}
	var servers, profiles []string
	for _, p := range pipelines {
		spec := kernel.Decode[kernel.PipelineSpec](p.Spec)
		for _, ref := range spec.SignalSourceRefs {
			if ref.Name == name {
				servers = append(servers, p.Metadata.Name)
				profiles = append(profiles, spec.ProfileRef.Name)
			}
		}
	}
	sort.Strings(servers)
	src.Pipeline = strings.Join(servers, ", ")
	if len(profiles) == 1 {
		src.Profile = profiles[0]
	}
	if !src.Wired {
		src.Patch = `kubectl patch pipeline <name> --type=json -p ` +
			`'[{"op":"add","path":"/spec/signalSourceRefs/-","value":{"name":"` + name + `"}}]'`
	}
	return src
}

// ReadyPipelineEntries is the vocabulary built from the Pipelines this console
// already holds, offered when the manager cannot answer: a composer with no
// listing is worse than one built from a second source.
func ReadyPipelineEntries(pipelines []*kernel.Object) []contract.Entry {
	out := []contract.Entry{}
	for _, p := range pipelines {
		if c := p.Condition("Ready"); c == nil || c.Status != "True" {
			continue
		}
		profile := kernel.Decode[kernel.PipelineSpec](p.Spec).ProfileRef.Name
		out = append(out, contract.Entry{
			Kind: "pipeline", Name: p.Metadata.Name, Position: "general",
			Description: profile, Profile: profile, Icon: kernel.IconOf(p),
		})
	}
	return out
}

// SortEntries orders the composer's entries by name.
func SortEntries(entries []contract.Entry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
}

// ThreadFor resolves a conversation's console thread: the thread bound to
// consoleChannel, once established. A bound-but-not-yet-established thread
// carries an empty ThreadID (ensure-topic queued, not yet answered), and
// reporting it as joined would send an empty threadId downstream, which the
// manager refuses as "threadId is required".
func ThreadFor(obj *kernel.Object, consoleChannel string) (thread string, ok bool) {
	if consoleChannel == "" || obj == nil {
		return "", false
	}
	for _, t := range kernel.ConversationView(obj).Status.Threads {
		if t.Channel == consoleChannel && t.ThreadID != "" {
			return t.ThreadID, true
		}
	}
	return "", false
}
