package controller

import (
	"context"
	"testing"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconfetch"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/iconsync"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// An unattempted outcome (an aops: reference, an empty one, or one the
// library already holds) changes nothing when there was never a condition
// to begin with — the ordinary, overwhelmingly common case.
func TestIconChangedFalseWhenNeitherSideHasAnything(t *testing.T) {
	if iconChanged(nil, iconsync.Outcome{}) {
		t.Fatal("expected no change: nothing attempted, nothing recorded")
	}
}

// An object whose spec.icon moves OFF a fetched reference — back to an
// aops: name, or cleared — must report a change: a previously set
// IconFetched condition is now stale and has to go, even though the new
// Sync outcome itself is the silent, unattempted kind.
func TestIconChangedTrueWhenMovingOffAFetchedReference(t *testing.T) {
	conds := []metav1.Condition{{
		Type: ConditionIconFetched, Status: metav1.ConditionFalse, Reason: "FetchFailed", Message: "boom",
	}}
	if !iconChanged(conds, iconsync.Outcome{}) {
		t.Fatal("expected a change: a stale IconFetched condition must be removed")
	}
}

// applyIcon actually performs the removal iconChanged promised.
func TestApplyIconRemovesAStaleConditionOnAnUnattemptedOutcome(t *testing.T) {
	conds := []metav1.Condition{{
		Type: ConditionIconFetched, Status: metav1.ConditionFalse, Reason: "FetchFailed", Message: "boom",
	}}
	applyIcon(&conds, iconsync.Outcome{})
	if apimeta.FindStatusCondition(conds, ConditionIconFetched) != nil {
		t.Fatalf("expected IconFetched removed, got %+v", conds)
	}
}

// A repeated identical failure changes nothing — the reconciler's own
// "did anything change" guard must not re-patch every reconcile just
// because a reference it can never reach keeps failing the same way.
func TestIconChangedFalseWhenTheSameFailureRepeats(t *testing.T) {
	outcome := iconsync.Outcome{Attempted: true, Failed: true, Message: "same error every time"}
	cond, ok := iconCondition(outcome)
	if !ok {
		t.Fatal("expected an attempted, failed outcome to produce a condition")
	}
	conds := []metav1.Condition{cond}
	if iconChanged(conds, outcome) {
		t.Fatal("expected no change: the same failure is already recorded")
	}
}

// A newly attempted, successful fetch is a change from nothing recorded.
func TestIconChangedTrueOnAFreshSuccess(t *testing.T) {
	if !iconChanged(nil, iconsync.Outcome{Attempted: true}) {
		t.Fatal("expected a change: a fresh success has nothing to compare against")
	}
}

// fakeIconLibrary is a minimal, local state.IconLibrary, mirroring
// iconsync's own test double — this package tests the reconciler's
// reaction to Sync's outcome, not the library itself.
type fakeIconLibrary struct{ stored map[state.Key]state.Icon }

func (f *fakeIconLibrary) Put(_ context.Context, ref state.Key, icon state.Icon) error {
	if f.stored == nil {
		f.stored = map[state.Key]state.Icon{}
	}
	f.stored[ref] = icon
	return nil
}

func (f *fakeIconLibrary) Get(_ context.Context, ref state.Key) (state.Icon, error) {
	icon, ok := f.stored[ref]
	if !ok {
		return state.Icon{}, state.ErrNotFound
	}
	return icon, nil
}

// A reference naming neither a URL nor a <set>:<name> form fails inside
// resolveURL, before any network dial — real Syncer, real iconfetch.Fetch,
// no network needed, deterministic.
func newFailingSyncer() *iconsync.Syncer {
	return iconsync.New(&fakeIconLibrary{}, iconfetch.DefaultConfig())
}

// This is the live-cluster regression (entity-icons task 23.4): an
// AgentProfile whose spec.icon names an unfetchable reference gains
// IconFetched=False, and once spec.icon moves to an aops: name, that
// Condition disappears — it must not go on reporting a failure for a
// reference the object no longer names. Before iconChanged/applyIcon, the
// reconciler only ever SET the condition and never removed it, so a live
// SignalSource left a stale FetchFailed Condition forever once its icon
// reference was fixed.
func TestIconSyncReconcilerClearsAStaleConditionOnceTheRefNoLongerNeedsFetching(t *testing.T) {
	profile := &agentopsv1alpha1.AgentProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "p1", Namespace: "ns-a"},
		Spec:       agentopsv1alpha1.AgentProfileSpec{Icon: "not-a-valid-reference-at-all"},
	}
	objs := []runtime.Object{profile}
	for _, o := range objs {
		if mo, ok := o.(metav1.Object); ok && mo.GetUID() == "" {
			mo.SetUID(types.UID(mo.GetName()))
		}
	}
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).
		WithStatusSubresource(&agentopsv1alpha1.AgentProfile{}).Build()

	binding := iconSyncBindings()[1] // "agentprofile"
	r := &IconSyncReconciler{Client: c, Sync: newFailingSyncer(), binding: binding}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "p1", Namespace: "ns-a"}}

	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	var got agentopsv1alpha1.AgentProfile
	if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	fetched := apimeta.FindStatusCondition(got.Status.Conditions, ConditionIconFetched)
	if fetched == nil || fetched.Status != metav1.ConditionFalse {
		t.Fatalf("expected IconFetched=False after the first reconcile, got %+v", got.Status.Conditions)
	}

	got.Spec.Icon = "aops:pipeline"
	if err := c.Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	var after agentopsv1alpha1.AgentProfile
	if err := c.Get(context.Background(), req.NamespacedName, &after); err != nil {
		t.Fatal(err)
	}
	if apimeta.FindStatusCondition(after.Status.Conditions, ConditionIconFetched) != nil {
		t.Fatalf("expected IconFetched removed once the ref moved to aops:, got %+v", after.Status.Conditions)
	}
}
