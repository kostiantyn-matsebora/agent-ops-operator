package kube

import (
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// This file holds the layouts of the closed inventory: the one place the
// backend names a kind. A layout is a handful of functions over the typed
// object, so each narrows the client.Object it is handed once and maps.

// maxRunHistory bounds status.runs[] on the stored object, so a long-lived
// conversation cannot grow its CR without limit. The number is the contract's,
// shared with every other backend.
const maxRunHistory = state.RunHistoryLimit

func asConversation(obj client.Object) *agentopsv1alpha1.Conversation {
	return obj.(*agentopsv1alpha1.Conversation) //nolint:forcetypeassert // the layout's New returns exactly this type
}

// ConversationLayout maps the conversation control record onto a Conversation:
// spec and metadata through the main endpoint, status through the subresource,
// the runs left to RunsLayout.
func ConversationLayout() Layout[state.ConversationRecord] {
	return Layout[state.ConversationRecord]{
		Decl:    state.StoreDeclarations.Conversations,
		New:     func() client.Object { return &agentopsv1alpha1.Conversation{} },
		NewList: func() client.ObjectList { return &agentopsv1alpha1.ConversationList{} },
		Read: func(obj client.Object) (state.ConversationRecord, bool) {
			return toRecord(asConversation(obj)), true
		},
		Init:        func(obj client.Object, rec state.ConversationRecord) { applySpecAndMeta(asConversation(obj), rec) },
		WriteMain:   func(obj client.Object, rec state.ConversationRecord) { applySpecAndMeta(asConversation(obj), rec) },
		WriteStatus: func(obj client.Object, rec state.ConversationRecord) { applyStatus(asConversation(obj), rec) },
		StatusDrift: conversationStatusDrift,
		Finalizers:  func(rec state.ConversationRecord) []string { return rec.Finalizers },
		Prefilter: map[string]func(client.Object, string) bool{
			state.ByID.Name(): func(obj client.Object, v string) bool {
				return string(asConversation(obj).UID) == v
			},
			state.ByCorrelationID.Name(): func(obj client.Object, v string) bool {
				return asConversation(obj).Spec.CorrelationID == v
			},
			state.ByPipelineAndPhase.Name(): func(obj client.Object, v string) bool {
				c := asConversation(obj)
				return state.IndexValue(objectRefToRef(c.Spec.PipelineRef), string(c.Status.Phase)) == v
			},
			state.ByPhase.Name(): func(obj client.Object, v string) bool {
				return string(asConversation(obj).Status.Phase) == v
			},
			state.ByCausedBy.Name(): func(obj client.Object, v string) bool {
				c := asConversation(obj)
				return c.Spec.CausedBy != nil && c.Spec.CausedBy.Parent == v
			},
			state.ByNameBase.Name(): func(obj client.Object, v string) bool {
				return asConversation(obj).Labels[agentopsv1alpha1.LabelNameBase] == v
			},
		},
	}
}

// conversationStatusDrift reports whether current differs from base in any
// status field other than Runs. An update never writes Runs, and an append or a
// grow only changes them, so a difference there is not a competing write to the
// update's own fields.
func conversationStatusDrift(base, current client.Object) bool {
	b := asConversation(base).Status.DeepCopy()
	cur := asConversation(current).Status
	b.Runs = cur.Runs
	return !equality.Semantic.DeepEqual(b, &cur)
}

// RunsLayout maps a conversation's runs onto Conversation.status.runs[].
func RunsLayout() AppendedLayout[state.ConversationRecord, state.Run] {
	return AppendedLayout[state.ConversationRecord, state.Run]{
		Parent:     ConversationLayout(),
		Items:      state.StoreDeclarations.Runs,
		ReadItems:  func(obj client.Object) []state.Run { return toRuns(asConversation(obj).Status.Runs) },
		WriteItems: func(obj client.Object, runs []state.Run) { asConversation(obj).Status.Runs = toRunStatuses(runs) },
		MaxItems:   maxRunHistory,
	}
}

// mapSlice maps every element of in through f; an empty list is nil, the
// shape both the stored and the contract side treat as "none".
func mapSlice[From, To any](in []From, f func(From) To) []To {
	if len(in) == 0 {
		return nil
	}
	out := make([]To, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

// toRuns maps a status.runs list; an empty one is nil.
func toRuns(in []agentopsv1alpha1.RunStatus) []state.Run { return mapSlice(in, toRun) }

func toRunStatuses(in []state.Run) []agentopsv1alpha1.RunStatus { return mapSlice(in, toRunStatus) }
