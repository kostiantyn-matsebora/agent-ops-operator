package store

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/signals/domain/phase"
)

// The kube layouts of the three collections the module owns: each maps its
// record onto the objects the kube backend stores (a Signal, and the status of
// a SignalSource), through the generic layout the backend exports. This is the
// one place the module names a stored kind.

func asSignal(obj client.Object) *agentopsv1alpha1.Signal {
	return obj.(*agentopsv1alpha1.Signal) //nolint:forcetypeassert // the layout's New returns exactly this type
}

func asSource(obj client.Object) *agentopsv1alpha1.SignalSource {
	return obj.(*agentopsv1alpha1.SignalSource) //nolint:forcetypeassert // the layout's New returns exactly this type
}

// OpenKube opens the module's three collections over the kube backend, in the
// control namespace beside every other control-plane kind. The Signals expiry
// sweep is returned, not started: the caller runs it where it runs the
// backend's own.
func OpenKube(c client.WithWatch, ns kernel.Namespaces, opts ...kube.Option) (Collections, Sweep, error) {
	signals, err := kube.OpenExpiring(c, ns.Control, SignalLayout(), opts...)
	if err != nil {
		return Collections{}, nil, err
	}
	cooldowns, err := kube.Open(c, ns.Control, CooldownLayout(), opts...)
	if err != nil {
		return Collections{}, nil, err
	}
	receipts, err := kube.Open(c, ns.Control, ReceiptLayout(), opts...)
	if err != nil {
		return Collections{}, nil, err
	}
	return Collections{Signals: signals, Cooldowns: cooldowns, Receipts: receipts}, signals, nil
}

// Sweep is a background sweep a backend needs run beside the manager.
type Sweep interface{ Run(ctx context.Context) }

// SignalLayout maps a signal record onto a Signal: publication fields and the
// owner link at create, status through the subresource, the expiry annotation
// settled after it.
func SignalLayout() kube.Layout[SignalRecord] {
	return kube.Layout[SignalRecord]{
		Decl:    SignalsDecl,
		New:     func() client.Object { return &agentopsv1alpha1.Signal{} },
		NewList: func() client.ObjectList { return &agentopsv1alpha1.SignalList{} },
		Read: func(obj client.Object) (SignalRecord, bool) {
			return toSignalRecord(asSignal(obj)), true
		},
		Init: func(obj client.Object, rec SignalRecord) { applySignalSpec(asSignal(obj), rec) },
		// A stored Signal's spec is never rewritten: the main endpoint carries
		// the expiry annotation alone.
		WriteMain: func(obj client.Object, rec SignalRecord) {
			kube.SetExpiresAt(&asSignal(obj).ObjectMeta, rec.ExpiresAt)
		},
		WriteStatus: func(obj client.Object, rec SignalRecord) { applySignalStatus(asSignal(obj), rec) },
		StatusFirst: true,
		Prefilter: map[string]func(client.Object, string) bool{
			SignalNonTerminalBySource.Name(): func(obj client.Object, v string) bool {
				s := asSignal(obj)
				return s.Spec.SourceRef.Name == v && !phase.Terminal(string(s.Status.Phase))
			},
			SignalNonTerminalByInitiation.Name(): func(obj client.Object, v string) bool {
				s := asSignal(obj)
				return state.IndexValue(s.Spec.SourceRef.Name, s.Spec.InitiationID) == v && !phase.Terminal(string(s.Status.Phase))
			},
			SignalBySource.Name(): func(obj client.Object, v string) bool {
				return asSignal(obj).Spec.SourceRef.Name == v
			},
		},
	}
}

// sourceKey locates a record keyed by a source's name: the source itself.
func sourceKey(key state.Key) (string, string, error) { return string(key), "", nil }

// CooldownLayout maps a source's cooldown window onto SignalSource.status.cooldown,
// written by the same status merge patch the router always made.
func CooldownLayout() kube.Layout[CooldownWindow] {
	read := func(obj client.Object) (CooldownWindow, bool) {
		cd := asSource(obj).Status.Cooldown
		return CooldownWindow{Entries: toCooldownEntries(cd)}, len(cd) > 0
	}
	return kube.Layout[CooldownWindow]{
		Decl:    CooldownsDecl,
		New:     func() client.Object { return &agentopsv1alpha1.SignalSource{} },
		NewList: func() client.ObjectList { return &agentopsv1alpha1.SignalSourceList{} },
		Part: &kube.Part[CooldownWindow]{
			Locate: sourceKey,
			Read:   func(obj client.Object, _ string) (CooldownWindow, bool) { return read(obj) },
			Write: func(obj client.Object, _ string, w CooldownWindow) {
				asSource(obj).Status.Cooldown = toAPICooldownEntries(w.Entries)
			},
			Clear: func(obj client.Object, _ string) { asSource(obj).Status.Cooldown = nil },
			Enumerate: func(obj client.Object) []kube.Entry[CooldownWindow] {
				if w, ok := read(obj); ok {
					return []kube.Entry[CooldownWindow]{{Key: state.Key(obj.GetName()), Record: w}}
				}
				return nil
			},
			Status: true,
		},
	}
}

// ReceiptLayout maps a source's receipt counters onto
// SignalSource.status.receivedTotal and lastReceived.
func ReceiptLayout() kube.Layout[Received] {
	read := func(obj client.Object) (Received, bool) {
		st := asSource(obj).Status
		out := Received{Total: st.ReceivedTotal, Last: kube.MetaTimeToTimePtr(st.LastReceived)}
		return out, st.ReceivedTotal != 0 || st.LastReceived != nil
	}
	return kube.Layout[Received]{
		Decl:    ReceiptsDecl,
		New:     func() client.Object { return &agentopsv1alpha1.SignalSource{} },
		NewList: func() client.ObjectList { return &agentopsv1alpha1.SignalSourceList{} },
		Part: &kube.Part[Received]{
			Locate: sourceKey,
			Read:   func(obj client.Object, _ string) (Received, bool) { return read(obj) },
			Write: func(obj client.Object, _ string, r Received) {
				st := &asSource(obj).Status
				st.ReceivedTotal = r.Total
				st.LastReceived = kube.TimeToMetaTimePtr(r.Last)
			},
			Clear: func(obj client.Object, _ string) {
				st := &asSource(obj).Status
				st.ReceivedTotal, st.LastReceived = 0, nil
			},
			Enumerate: func(obj client.Object) []kube.Entry[Received] {
				if r, ok := read(obj); ok {
					return []kube.Entry[Received]{{Key: state.Key(obj.GetName()), Record: r}}
				}
				return nil
			},
			Status: true,
		},
	}
}

const signalSourceKind = "SignalSource"

// toSignalRecord maps a Signal to the record it carries (api -> state), used
// by Get, List and Watch.
func toSignalRecord(sig *agentopsv1alpha1.Signal) SignalRecord {
	sp, st := sig.Spec, sig.Status
	rec := SignalRecord{
		Name:      sig.Name,
		ID:        string(sig.UID),
		CreatedAt: sig.CreationTimestamp.UTC(),
		SourceID:  ownerSourceID(sig),

		SourceRef:    sp.SourceRef.Name,
		Adapter:      sp.Adapter,
		InitiationID: sp.InitiationID,
		SignalID:     sp.SignalID,
		Kind:         sp.Kind,
		Title:        sp.Title,
		Severity:     string(sp.Severity),
		Labels:       sp.Labels,
		Reader:       sp.Reader,
		Payload:      sp.Payload,

		Phase:          string(st.Phase),
		Reason:         string(st.Reason),
		Attempts:       st.Attempts,
		FirstAttemptAt: kube.MetaTimeToTimePtr(st.FirstAttemptAt),
		CompletedAt:    kube.MetaTimeToTimePtr(st.CompletedAt),
		ConsumedBy:     st.ConsumedBy,
		ConsumedAt:     kube.MetaTimeToTimePtr(st.ConsumedAt),

		ExpiresAt: kube.ExpiresAtFromAnnotations(sig.Annotations),
	}
	for _, c := range st.Claimants {
		rec.Claimants = append(rec.Claimants, SignalClaimant{
			Kind: string(c.Ref.Kind), Name: c.Ref.Name, State: string(c.State),
			ConversationRef: kube.ObjectRefToRef(c.ConversationRef), Reason: c.Reason,
		})
	}
	return rec
}

// ownerSourceID reads the opaque source identity back off the controller
// owner reference Create set.
func ownerSourceID(sig *agentopsv1alpha1.Signal) string {
	for _, o := range sig.OwnerReferences {
		if o.Kind == signalSourceKind && o.Controller != nil && *o.Controller {
			return string(o.UID)
		}
	}
	return ""
}

// applySignalSpec writes rec's publication fields and owner link onto sig. It
// is used by Create only: a stored Signal's spec is never rewritten.
func applySignalSpec(sig *agentopsv1alpha1.Signal, rec SignalRecord) {
	sig.Spec = agentopsv1alpha1.SignalSpec{
		SourceRef:    agentopsv1alpha1.ObjectRef{Name: rec.SourceRef},
		Adapter:      rec.Adapter,
		InitiationID: rec.InitiationID,
		SignalID:     rec.SignalID,
		Kind:         rec.Kind,
		Title:        rec.Title,
		Severity:     agentopsv1alpha1.Severity(rec.Severity),
		Labels:       rec.Labels,
		Reader:       rec.Reader,
		Payload:      rec.Payload,
	}
	if rec.SourceID != "" {
		yes := true
		// The same reference controllerutil.SetControllerReference writes, so
		// the stored object is unchanged.
		sig.OwnerReferences = []metav1.OwnerReference{{
			APIVersion:         agentopsv1alpha1.GroupVersion.String(),
			Kind:               signalSourceKind,
			Name:               rec.SourceRef,
			UID:                types.UID(rec.SourceID),
			Controller:         &yes,
			BlockOwnerDeletion: &yes,
		}}
	}
	kube.SetExpiresAt(&sig.ObjectMeta, rec.ExpiresAt)
}

// applySignalStatus writes rec's status fields onto sig.
func applySignalStatus(sig *agentopsv1alpha1.Signal, rec SignalRecord) {
	st := agentopsv1alpha1.SignalStatus{
		Phase:          agentopsv1alpha1.SignalPhase(rec.Phase),
		Reason:         agentopsv1alpha1.SignalDropReason(rec.Reason),
		Attempts:       rec.Attempts,
		FirstAttemptAt: kube.TimeToMetaTimePtr(rec.FirstAttemptAt),
		CompletedAt:    kube.TimeToMetaTimePtr(rec.CompletedAt),
		ConsumedBy:     rec.ConsumedBy,
		ConsumedAt:     kube.TimeToMetaTimePtr(rec.ConsumedAt),
	}
	for _, c := range rec.Claimants {
		st.Claimants = append(st.Claimants, agentopsv1alpha1.SignalClaimant{
			Ref:             agentopsv1alpha1.ClaimantRef{Kind: agentopsv1alpha1.ClaimantKind(c.Kind), Name: c.Name},
			State:           agentopsv1alpha1.ClaimantState(c.State),
			ConversationRef: kube.RefToObjectRef(c.ConversationRef),
			Reason:          c.Reason,
		})
	}
	sig.Status = st
}

// toCooldownEntries maps a source's recorded window to the contract's.
func toCooldownEntries(in []agentopsv1alpha1.CooldownEntry) []CooldownEntry {
	return kube.MapSlice(in, func(e agentopsv1alpha1.CooldownEntry) CooldownEntry {
		return CooldownEntry{InitiationID: e.InitiationID, At: e.At.UTC()}
	})
}

func toAPICooldownEntries(in []CooldownEntry) []agentopsv1alpha1.CooldownEntry {
	return kube.MapSlice(in, func(e CooldownEntry) agentopsv1alpha1.CooldownEntry {
		return agentopsv1alpha1.CooldownEntry{InitiationID: e.InitiationID, At: metav1.NewTime(e.At)}
	})
}
