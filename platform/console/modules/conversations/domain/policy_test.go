package domain

import (
	"strings"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/core/coretest"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/console/modules/conversations/contract"
)

func conv(name, spec, status string) *kernel.Object {
	return coretest.Obj("conversations", name, "1", spec, status)
}

func TestFilterMatchesEveryPredicate(t *testing.T) {
	s := contract.Summary{
		Name: "fix-disk", Title: "Disk", Phase: "Working", Pipeline: "ops", Profile: "eng", Errored: true, Unread: true,
		Mine: true, AgeSeconds: 30, Threads: []kernel.ThreadBinding{{Channel: "console"}},
	}
	for name, f := range map[string]contract.Filter{
		"empty": {}, "phase": {Phase: "working"}, "pipeline": {Pipeline: "ops"}, "profile": {Profile: "eng"},
		"channel": {Channel: "console"}, "errored": {Errored: true}, "unread": {Unread: true}, "mine": {Mine: true},
		"age": {MaxAge: 60}, "search": {Search: "DISK"},
	} {
		if !Matches(f, &s) {
			t.Errorf("%s must match", name)
		}
	}
	for name, f := range map[string]contract.Filter{
		"phase": {Phase: "idle"}, "pipeline": {Pipeline: "x"}, "profile": {Profile: "x"}, "channel": {Channel: "slack"},
		"age": {MaxAge: 10}, "search": {Search: "nope"},
	} {
		if Matches(f, &s) {
			t.Errorf("%s must not match", name)
		}
	}
	if Matches(contract.Filter{Errored: true}, &contract.Summary{}) || Matches(contract.Filter{Unread: true}, &contract.Summary{}) ||
		Matches(contract.Filter{Mine: true}, &contract.Summary{}) {
		t.Error("a flag filter excludes what lacks the flag")
	}
}

func TestCloseAndDeleteRefusalsReadCachedStateOnly(t *testing.T) {
	member := conv("m", `{"causedBy":{"parent":"p","entry":"e"}}`, `{"phase":"Idle"}`)
	working := conv("w", `{}`, `{"phase":"Working"}`)
	going := conv("g", `{}`, `{"phase":"Closed"}`)
	going.Metadata.DeletionTimestamp = "2026-08-12T10:00:00Z"
	live := conv("l", `{}`, `{"phase":"Idle"}`)
	done := conv("d", `{}`, `{"phase":"closed"}`)

	for _, tc := range []struct {
		obj     *kernel.Object
		working bool
		refused bool
	}{{member, false, true}, {working, false, true}, {working, true, false}, {going, false, true}, {live, false, false}} {
		if _, got := CloseRefusal(tc.obj, tc.working); got != tc.refused {
			t.Errorf("CloseRefusal(%s, %v) = %v", tc.obj.Metadata.Name, tc.working, got)
		}
	}
	for obj, refused := range map[*kernel.Object]bool{member: true, going: true, live: true, working: true, done: false} {
		if _, got := DeleteRefusal(obj); got != refused {
			t.Errorf("DeleteRefusal(%s) = %v", obj.Metadata.Name, got)
		}
	}
}

func TestAThreadIsJoinedOnlyOnceItIsEstablished(t *testing.T) {
	pending := conv("p", `{}`, `{"threads":[{"channel":"console","threadId":""}]}`)
	ready := conv("r", `{}`, `{"threads":[{"channel":"slack","threadId":"1"},{"channel":"console","threadId":"t9"}]}`)
	if _, ok := ThreadFor(pending, "console"); ok {
		t.Fatal("a bound-but-not-established thread has no id to send to")
	}
	if th, ok := ThreadFor(ready, "console"); !ok || th != "t9" {
		t.Fatalf("got %q %v", th, ok)
	}
	if _, ok := ThreadFor(ready, ""); ok {
		t.Fatal("with no console channel nothing is joined")
	}
	if _, ok := ThreadFor(nil, "console"); ok {
		t.Fatal("no conversation, no thread")
	}
}

func TestJoinHintNamesTheFixForEachWayAConversationIsNotJoined(t *testing.T) {
	for name, tc := range map[string]struct {
		s       contract.Summary
		channel string
		want    string
	}{
		"no channel":     {contract.Summary{}, "", "create a Channel with spec.adapter: console"},
		"coordinator":    {contract.Summary{Coordinator: "triage"}, "console", "Coordinator triage"},
		"unattributable": {contract.Summary{}, "console", "Pipeline that originated it"},
		"pipeline":       {contract.Summary{Pipeline: "ops"}, "console", "kubectl patch pipeline ops"},
	} {
		hint := JoinHint(tc.s, tc.channel, "console")
		if hint["reason"] == "" || !strings.Contains(hint["fix"], tc.want) {
			t.Errorf("%s: %v", name, hint)
		}
	}
}

func TestPagingByTreeNeverSplitsAnOverflowingOffset(t *testing.T) {
	rows := []contract.Summary{{Name: "a"}, {Name: "b"}}
	if got := PageByTree(rows, map[string]string{}, 5, 10); len(got) != 0 {
		t.Fatalf("an offset past the end is an empty page, got %v", got)
	}
	if got := PageByTree(rows, map[string]string{"b": "a"}, 0, 1); len(got) != 2 {
		t.Fatalf("a member rides with its root: %v", got)
	}
}

func TestNameTheParentRewritesAnIDToItsNameAndLeavesTheRestAlone(t *testing.T) {
	s := contract.Summary{CausedBy: &kernel.Provenance{Parent: "uid-1", Entry: "e"}}
	NameTheParent(&s, map[string]string{"uid-1": "root"})
	if s.CausedBy.Parent != "root" {
		t.Fatalf("%+v", s.CausedBy)
	}
	NameTheParent(&s, map[string]string{})
	NameTheParent(&contract.Summary{}, map[string]string{"x": "y"})
	if s.CausedBy.Parent != "root" {
		t.Fatal("an unknown parent, or none, is left as it was")
	}
}

func TestARouteCountedThroughAMemberChainStopsAtACycle(t *testing.T) {
	a := conv("a", `{"causedBy":{"parent":"b"}}`, `{}`)
	b := conv("b", `{"causedBy":{"parent":"a"}}`, `{}`)
	byName := map[string]*kernel.Object{"a": a, "b": b}
	if root := CoordinatorRootOf(a, byName); root == nil {
		t.Fatal("a cycle must terminate")
	}
	lone := conv("lone", `{"causedBy":{"parent":"gone"}}`, `{}`)
	if CoordinatorRootOf(lone, map[string]*kernel.Object{}) != lone {
		t.Fatal("a missing parent stops the walk at the conversation last found")
	}
}
