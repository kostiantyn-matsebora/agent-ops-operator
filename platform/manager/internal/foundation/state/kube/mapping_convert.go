package kube

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

func toStateThreadBindings(tbs []agentopsv1alpha1.ThreadBinding) []state.ThreadBinding {
	if tbs == nil {
		return nil
	}
	out := make([]state.ThreadBinding, len(tbs))
	for i, tb := range tbs {
		out[i] = state.ThreadBinding{
			Channel:          tb.Channel,
			ThreadID:         tb.ThreadID,
			ReadAt:           tb.ReadAt,
			ReadTracked:      tb.ReadTracked,
			Readers:          toStateReaderMarks(tb.Readers),
			UndeliveredReply: tb.UndeliveredReply,
			Claim:            toStateOpClaim(tb.Claim),
		}
	}
	return out
}

func toAPIThreadBindings(tbs []state.ThreadBinding) []agentopsv1alpha1.ThreadBinding {
	if tbs == nil {
		return nil
	}
	out := make([]agentopsv1alpha1.ThreadBinding, len(tbs))
	for i, tb := range tbs {
		out[i] = agentopsv1alpha1.ThreadBinding{
			Channel:          tb.Channel,
			ThreadID:         tb.ThreadID,
			ReadAt:           tb.ReadAt,
			ReadTracked:      tb.ReadTracked,
			Readers:          toAPIReaderMarks(tb.Readers),
			UndeliveredReply: tb.UndeliveredReply,
			Claim:            toAPIOpClaim(tb.Claim),
		}
	}
	return out
}

func toStateReaderMarks(rs []agentopsv1alpha1.ReaderMark) []state.ReaderMark {
	if rs == nil {
		return nil
	}
	out := make([]state.ReaderMark, len(rs))
	for i, r := range rs {
		out[i] = state.ReaderMark{Key: r.Key, ReadAt: r.ReadAt}
	}
	return out
}

func toAPIReaderMarks(rs []state.ReaderMark) []agentopsv1alpha1.ReaderMark {
	if rs == nil {
		return nil
	}
	out := make([]agentopsv1alpha1.ReaderMark, len(rs))
	for i, r := range rs {
		out[i] = agentopsv1alpha1.ReaderMark{Key: r.Key, ReadAt: r.ReadAt}
	}
	return out
}

func toStateOpClaim(c *agentopsv1alpha1.OpClaim) *state.OpClaim {
	if c == nil {
		return nil
	}
	return &state.OpClaim{Holder: c.Holder, ClaimedAt: c.ClaimedAt.UTC()}
}

func toAPIOpClaim(c *state.OpClaim) *agentopsv1alpha1.OpClaim {
	if c == nil {
		return nil
	}
	return &agentopsv1alpha1.OpClaim{Holder: c.Holder, ClaimedAt: metav1.NewTime(c.ClaimedAt)}
}

func toStateConditions(cs []metav1.Condition) []state.Condition {
	if cs == nil {
		return nil
	}
	out := make([]state.Condition, len(cs))
	for i, c := range cs {
		out[i] = state.Condition{
			Type:               c.Type,
			Status:             string(c.Status),
			Reason:             c.Reason,
			Message:            c.Message,
			ObservedGeneration: c.ObservedGeneration,
			LastTransitionTime: c.LastTransitionTime.UTC(),
		}
	}
	return out
}

func toAPIConditions(cs []state.Condition) []metav1.Condition {
	if cs == nil {
		return nil
	}
	out := make([]metav1.Condition, len(cs))
	for i, c := range cs {
		out[i] = metav1.Condition{
			Type:               c.Type,
			Status:             metav1.ConditionStatus(c.Status),
			Reason:             c.Reason,
			Message:            c.Message,
			ObservedGeneration: c.ObservedGeneration,
			LastTransitionTime: metav1.NewTime(c.LastTransitionTime),
		}
	}
	return out
}

// refToObjectRef/objectRefToRef convert state.Ref (a bare string, empty
// meaning "no reference" — record.go's own doc on the Ref alias) to/from
// the pointer-optional *v1alpha1.ObjectRef most spec fields use.
func refToObjectRef(r state.Ref) *agentopsv1alpha1.ObjectRef {
	if r == "" {
		return nil
	}
	return &agentopsv1alpha1.ObjectRef{Name: r}
}

func objectRefToRef(r *agentopsv1alpha1.ObjectRef) state.Ref {
	if r == nil {
		return ""
	}
	return r.Name
}

func refsToObjectRefs(refs []state.Ref) []agentopsv1alpha1.ObjectRef {
	if refs == nil {
		return nil
	}
	out := make([]agentopsv1alpha1.ObjectRef, len(refs))
	for i, r := range refs {
		out[i] = agentopsv1alpha1.ObjectRef{Name: r}
	}
	return out
}

func objectRefsToRefs(refs []agentopsv1alpha1.ObjectRef) []state.Ref {
	if refs == nil {
		return nil
	}
	out := make([]state.Ref, len(refs))
	for i, r := range refs {
		out[i] = r.Name
	}
	return out
}

// keyToObjectRef/objectRefToKey convert a state.Key (used for
// InputItem/RecordedInput's PayloadRef, naming a Blob) to/from the
// *v1alpha1.ObjectRef those fields carry on the CRD side.
func keyToObjectRef(k state.Key) *agentopsv1alpha1.ObjectRef {
	if k == "" {
		return nil
	}
	return &agentopsv1alpha1.ObjectRef{Name: string(k)}
}

func objectRefToKey(r *agentopsv1alpha1.ObjectRef) state.Key {
	if r == nil {
		return ""
	}
	return state.Key(r.Name)
}

// metaTimeToTimePtr/timeToMetaTimePtr convert between the contract's plain
// *time.Time and the CRD's *metav1.Time, preserving nil exactly (a nil
// pointer on one side maps to a nil pointer on the other, never a
// zero-value instant) so a round trip never invents a timestamp nobody
// wrote.
func metaTimeToTimePtr(t *metav1.Time) *time.Time {
	if t == nil {
		return nil
	}
	tt := t.UTC()
	return &tt
}

func timeToMetaTimePtr(t *time.Time) *metav1.Time {
	if t == nil {
		return nil
	}
	mt := metav1.NewTime(*t)
	return &mt
}
