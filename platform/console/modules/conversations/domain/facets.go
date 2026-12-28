package domain

import (
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

// Facets lists what EXISTS across the conversations, so the UI builds its filter
// dropdowns from the cluster rather than from a hardcoded list that drifts.
func Facets(convs, pipelines []*kernel.Object) map[string][]string {
	phases, profiles, pipes, channels := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, o := range convs {
		v := kernel.ConversationView(o)
		if v.Status.Phase != "" {
			phases[v.Status.Phase] = true
		}
		if v.Spec.ProfileRef.Name != "" {
			profiles[v.Spec.ProfileRef.Name] = true
		}
		if p := kernel.AttributePipeline(o, pipelines); p != "" {
			pipes[p] = true
		}
		for _, t := range v.Status.Threads {
			channels[t.Channel] = true
		}
	}
	return map[string][]string{
		"phase": SortedKeys(phases), "profile": SortedKeys(profiles),
		"pipeline": SortedKeys(pipes), "channel": SortedKeys(channels),
	}
}

// RouteActivity counts the conversations each route node opened. A conversation
// keys the map by whichever route resolves: the Pipeline that opened it, or the
// Coordinator its root was caused by, directly or through a member. Keys are
// "<kind>/<name>".
func RouteActivity(convs, pipelines, coordinators []*kernel.Object) map[string]contract.Activity {
	out := map[string]contract.Activity{}
	byName := make(map[string]*kernel.Object, len(convs))
	for _, conv := range convs {
		byName[conv.Metadata.Name] = conv
		// causedBy.parent holds the parent's system ID (conversation-identity).
		if conv.Metadata.UID != "" {
			byName[conv.Metadata.UID] = conv
		}
	}
	for _, conv := range convs {
		id := routeOf(conv, byName, pipelines, coordinators)
		if id == "" {
			continue
		}
		counts := out[id]
		counts.Recent++
		if kernel.ConversationView(conv).Status.Inflight != nil {
			counts.Active++
		}
		out[id] = counts
	}
	return out
}

func routeOf(conv *kernel.Object, byName map[string]*kernel.Object, pipelines, coordinators []*kernel.Object) string {
	if p := kernel.AttributePipeline(conv, pipelines); p != "" {
		return kernel.KindPipelines + "/" + p
	}
	if co := kernel.AttributeCoordinator(CoordinatorRootOf(conv, byName), coordinators); co != "" {
		return kernel.KindCoordinators + "/" + co
	}
	return ""
}
