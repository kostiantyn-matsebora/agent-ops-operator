package handler

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
)

func pipeline(name, profile string, ready bool) *agentopsv1alpha1.Pipeline {
	p := &agentopsv1alpha1.Pipeline{}
	p.Namespace, p.Name = testNS, name
	p.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profile}
	status := metav1.ConditionFalse
	if ready {
		status = metav1.ConditionTrue
	}
	p.Status.Conditions = []metav1.Condition{{
		Type: "Ready", Status: status, Reason: "T", LastTransitionTime: metav1.Now(),
	}}
	return p
}

func coordinator(name, profile string, ready bool) *agentopsv1alpha1.Coordinator {
	co := &agentopsv1alpha1.Coordinator{}
	co.Namespace, co.Name = testNS, name
	co.Spec.ProfileRef = &agentopsv1alpha1.ObjectRef{Name: profile}
	status := metav1.ConditionFalse
	if ready {
		status = metav1.ConditionTrue
	}
	co.Status.Conditions = []metav1.Condition{{
		Type: "Ready", Status: status, Reason: "T", LastTransitionTime: metav1.Now(),
	}}
	return co
}

func find(v channelsdomain.Vocabulary, name string) (channelsdomain.Entry, bool) {
	for _, e := range v.Entries {
		if e.Name == name {
			return e, true
		}
	}
	return channelsdomain.Entry{}, false
}

// The built-ins and their POSITIONS are the contract a surface filters on, so
// they are pinned by name. `agents` must be absent: it still works, but
// publishing it would register the retired noun into a transport's own menu.
func TestVocabularyPinsBuiltinsAndPositions(t *testing.T) {
	r, _, _ := closeFixture(t)
	v := r.Vocabulary(context.Background())

	for name, want := range map[string]channelsdomain.Position{
		"pipelines": channelsdomain.PositionGeneral,
		"help":      channelsdomain.PositionGeneral,
		"exit":      channelsdomain.PositionThread,
		"close":     channelsdomain.PositionThread,
	} {
		e, ok := find(v, name)
		if !ok {
			t.Fatalf("builtin %q missing from vocabulary", name)
		}
		if e.Kind != channelsdomain.KindBuiltin {
			t.Fatalf("builtin %q: kind %q", name, e.Kind)
		}
		if e.Position != want {
			t.Fatalf("builtin %q: position %q, want %q", name, e.Position, want)
		}
		if e.Description == "" {
			t.Fatalf("builtin %q has no description — it is menu text", name)
		}
	}
	if _, ok := find(v, RetiredListCommand); ok {
		t.Fatalf("retired listing name is published; it must work but never be offered")
	}
}

// Only Ready Pipelines are addressable, and the description comes from what the
// Pipeline already declares — no CRD field was added to carry prose.
func TestVocabularyPublishesOnlyReadyPipelines(t *testing.T) {
	r, _, _ := closeFixture(t,
		pipeline("k8s-observe", "k8s-engineer", true),
		pipeline("half-wired", "nobody", false),
	)
	v := r.Vocabulary(context.Background())

	e, ok := find(v, "k8s-observe")
	if !ok {
		t.Fatal("ready pipeline missing")
	}
	if e.Kind != channelsdomain.KindPipeline || e.Position != channelsdomain.PositionGeneral {
		t.Fatalf("pipeline entry: kind=%q position=%q", e.Kind, e.Position)
	}
	if e.Profile != "k8s-engineer" || e.Description != "k8s-engineer" {
		t.Fatalf("profile/description derived wrong: %+v", e)
	}
	if _, ok := find(v, "half-wired"); ok {
		t.Fatal("unready pipeline offered — it names wiring that does not resolve")
	}
}

// A Coordinator is addressable exactly as a Pipeline is (design D-B,
// chat-addressing-discovery), and only while Ready.
func TestVocabularyPublishesOnlyReadyCoordinators(t *testing.T) {
	r, _, _ := closeFixture(t,
		coordinator("incident-coordinator", "responder", true),
		coordinator("co-half-wired", "nobody", false),
	)
	v := r.Vocabulary(context.Background())

	e, ok := find(v, "incident-coordinator")
	if !ok {
		t.Fatal("ready coordinator missing")
	}
	if e.Kind != channelsdomain.KindCoordinator || e.Position != channelsdomain.PositionGeneral {
		t.Fatalf("coordinator entry: kind=%q position=%q", e.Kind, e.Position)
	}
	if e.Profile != "responder" || e.Description != "responder" {
		t.Fatalf("profile/description derived wrong: %+v", e)
	}
	if _, ok := find(v, "co-half-wired"); ok {
		t.Fatal("unready coordinator offered — it names wiring that does not resolve")
	}
}

// A Pipeline and a Coordinator share ONE name space (design D-B): both appear,
// sorted together by name, and an AgentCapability is never offered at all
// (chat-addressing-discovery).
func TestVocabularyMergesPipelinesAndCoordinatorsByName(t *testing.T) {
	r, _, _ := closeFixture(t,
		pipeline("z-pipe", "p", true),
		coordinator("a-coord", "c", true),
	)
	v := r.Vocabulary(context.Background())
	pipe, ok := find(v, "z-pipe")
	if !ok || pipe.Kind != channelsdomain.KindPipeline {
		t.Fatalf("pipeline entry missing or wrong kind: %+v", pipe)
	}
	co, ok := find(v, "a-coord")
	if !ok || co.Kind != channelsdomain.KindCoordinator {
		t.Fatalf("coordinator entry missing or wrong kind: %+v", co)
	}
	var pipeIdx, coIdx int
	for i, e := range v.Entries {
		if e.Name == "z-pipe" {
			pipeIdx = i
		}
		if e.Name == "a-coord" {
			coIdx = i
		}
	}
	if coIdx > pipeIdx {
		t.Fatalf("entries must sort by NAME across kinds, not by kind: coord at %d, pipeline at %d", coIdx, pipeIdx)
	}
}

// A hyphenated name is published UNCHANGED. Telegram cannot register one, and
// that is Telegram's problem to solve in its own adapter — the moment this
// package re-spells a name to suit a transport, the division is gone.
func TestVocabularyNeverRespellsForATransport(t *testing.T) {
	r, _, _ := closeFixture(t, pipeline("k8s-observe", "p", true))
	v := r.Vocabulary(context.Background())
	if _, ok := find(v, "k8s-observe"); !ok {
		t.Fatal("hyphenated name not published verbatim")
	}
	if _, ok := find(v, "k8s_observe"); ok {
		t.Fatal("manager published a transport-local spelling")
	}
}

// The revision is DERIVED, so the same entries must hash the same across
// processes — and an unrelated Pipeline edit must not wake every adapter.
func TestRevisionIgnoresUnpublishedFields(t *testing.T) {
	base := pipeline("k8s-observe", "k8s-engineer", true)
	r1, _, _ := closeFixture(t, base.DeepCopy())
	before := r1.Vocabulary(context.Background()).Revision

	noisy := base.DeepCopy()
	noisy.ResourceVersion = ""
	noisy.Labels = map[string]string{"unrelated": "edit"}
	noisy.Spec.SignalSourceRefs = []agentopsv1alpha1.ObjectRef{{Name: "some-source"}}
	r2, _, _ := closeFixture(t, noisy)
	after := r2.Vocabulary(context.Background()).Revision

	if before != after {
		t.Fatalf("revision changed on an unpublished field: %s -> %s", before, after)
	}
	if before == "" {
		t.Fatal("revision is empty")
	}
}

func TestRevisionChangesWhenAPipelineBecomesReady(t *testing.T) {
	notYet, _, _ := closeFixture(t, pipeline("k8s-observe", "p", false))
	ready, _, _ := closeFixture(t, pipeline("k8s-observe", "p", true))
	if a, b := notYet.Vocabulary(context.Background()).Revision,
		ready.Vocabulary(context.Background()).Revision; a == b {
		t.Fatalf("revision unchanged when a pipeline became addressable (%s)", a)
	}
}

// A Coordinator's entry carries the declared icon exactly as a Pipeline's
// does (channel-adapter-contract: "A declared Coordinator icon is published").
func TestVocabularyPublishesTheCoordinatorsDeclaredIcon(t *testing.T) {
	co := coordinator("triage", "responder", true)
	co.Spec.Icon = "aops:search"
	r, _, _ := closeFixture(t, co)
	v := r.Vocabulary(context.Background())

	e, ok := find(v, "triage")
	if !ok {
		t.Fatal("ready coordinator missing")
	}
	if e.Icon != "aops:search" {
		t.Fatalf("icon = %q, want the declared string verbatim", e.Icon)
	}
}

// No icon declared publishes none — never the kind default
// (channel-adapter-contract: "No icon declared publishes none").
func TestVocabularyPublishesNoIconWhenACoordinatorDeclaresNone(t *testing.T) {
	r, _, _ := closeFixture(t, coordinator("triage", "responder", true))
	v := r.Vocabulary(context.Background())

	e, ok := find(v, "triage")
	if !ok {
		t.Fatal("ready coordinator missing")
	}
	if e.Icon != "" {
		t.Fatalf("icon = %q, want none — the manager must not substitute a kind default", e.Icon)
	}
}

// A changed Coordinator icon changes the revision: revisionOf already hashes
// e.Icon, so this is the Coordinator case of the same guarantee a Pipeline
// already has (channel-adapter-contract: "A changed icon changes the revision").
func TestRevisionChangesWhenACoordinatorsIconChanges(t *testing.T) {
	before := coordinator("triage", "responder", true)
	before.Spec.Icon = "aops:search"
	r1, _, _ := closeFixture(t, before)
	rev1 := r1.Vocabulary(context.Background()).Revision

	after := coordinator("triage", "responder", true)
	after.Spec.Icon = "aops:observe"
	r2, _, _ := closeFixture(t, after)
	rev2 := r2.Vocabulary(context.Background()).Revision

	if rev1 == rev2 {
		t.Fatalf("revision unchanged when a coordinator's icon changed (%s)", rev1)
	}
}
