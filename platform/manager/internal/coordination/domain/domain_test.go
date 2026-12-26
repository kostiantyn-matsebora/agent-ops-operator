package domain

import (
	"errors"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/coordination/contract"
)

var errGone = errors.New("gone")

func lookupIn(links ...Link) Lookup {
	return func(id string) (Link, error) {
		for _, l := range links {
			if l.ID == id {
				return l, nil
			}
		}
		return Link{}, errGone
	}
}

func TestAncestryWalksToTheUncausedRootInOrder(t *testing.T) {
	root := Link{ID: "r", Name: "root", CoordinatorRef: "co-a"}
	mid := Link{ID: "m", Name: "mid", Caused: true, ParentID: "r"}
	leaf := Link{ID: "l", Name: "leaf", Caused: true, ParentID: "m"}
	chain, err := Ancestry(leaf, lookupIn(root, mid))
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 3 || chain[0].ID != "l" || chain[2].ID != "r" {
		t.Fatalf("want leaf, mid, root, got %+v", chain)
	}
	if got := CoordinatorChain(chain); !got["co-a"] || len(got) != 1 {
		t.Fatalf("the cycle guard's set is every Coordinator on the path, got %v", got)
	}
}

func TestAncestryFailsOnAnUnreadableParentAndOnAnEndlessChain(t *testing.T) {
	leaf := Link{ID: "l", Caused: true, ParentID: "gone"}
	if _, err := Ancestry(leaf, lookupIn()); !errors.Is(err, errGone) {
		t.Fatalf("a read failure must surface as itself, got %v", err)
	}
	loop := Link{ID: "x", Caused: true, ParentID: "x"}
	if _, err := Ancestry(loop, lookupIn(loop)); err == nil {
		t.Fatal("a chain that never reaches a root must fail")
	}
}

func TestResolveActing(t *testing.T) {
	root := Link{ID: "r", Name: "root", CoordinatorRef: "co-a"}
	member := Link{ID: "m", Name: "member", Caused: true, ParentID: "r"}
	cases := []struct {
		name string
		conv Link
		want Acting
	}{
		{"own root", root, Acting{Name: "co-a", RootName: "root"}},
		{"plain uncaused", Link{Name: "p"}, Acting{}},
		{"member of a root", member, Acting{Name: "co-a", RootName: "root"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveActing(tc.conv, func() ([]Link, error) { return Ancestry(tc.conv, lookupIn(root)) })
			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestScopeRules(t *testing.T) {
	scope := Acting{Name: "co-a", RootName: "mine"}
	sibling := Link{Name: "other", CoordinatorRef: "co-a"}
	if !IsOpenSiblingRoot(sibling, false, scope) || IsOpenSiblingRoot(sibling, true, scope) {
		t.Fatal("an open sibling root is in scope, a closed one is not")
	}
	if IsOpenSiblingRoot(Link{Name: "mine", CoordinatorRef: "co-a"}, false, scope) {
		t.Fatal("the caller's own root is never a sibling")
	}
	if IsOpenSiblingRoot(Link{Name: "m", Caused: true, CoordinatorRef: "co-a"}, false, scope) {
		t.Fatal("a member is never an uncaused root")
	}
	if IsOwnCoordinatorSiblingRoot(Link{Name: "x", CoordinatorRef: "co-b"}, scope) {
		t.Fatal("a different Coordinator's root is out of scope")
	}
	if !IsOwnCoordinatorSiblingRoot(sibling, scope) {
		t.Fatal("the widened bound admits an own-Coordinator sibling root")
	}
	if !IsDirectMember(Link{Caused: true, ParentID: "c"}, "c") || IsDirectMember(Link{Caused: true, ParentID: "d"}, "c") {
		t.Fatal("direct member means caused by exactly the caller")
	}
	if !RefusesSelfClose(Link{}, true) || RefusesSelfClose(Link{Caused: true}, true) || RefusesSelfClose(Link{}, false) {
		t.Fatal("only a person's own uncaused root refuses a self close")
	}
}

func TestHumanInitiation(t *testing.T) {
	if !IsHumanInitiated(OriginAddressed) || IsHumanInitiated(OriginMachineSignal) || !IsHumanInitiated(OriginChatSignal) {
		t.Fatal("no signal or a chat signal is a person, any other signal is a machine")
	}
}

func TestDirectMemberEntriesAreOneHopAndDeduplicated(t *testing.T) {
	got := DirectMemberEntries("r", []Link{
		{Caused: true, ParentID: "r", Entry: "a"}, {Caused: true, ParentID: "r", Entry: "a"},
		{Caused: true, ParentID: "other", Entry: "b"}, {Entry: "c"}, {Caused: true, ParentID: "r", Entry: "d"},
	})
	if len(got) != 2 || got[0] != "a" || got[1] != "d" {
		t.Fatalf("got %v", got)
	}
}

func TestBudgetRules(t *testing.T) {
	if AgentsSpent(nil) || AgentsSpent(&Budget{AgentsInvoked: 9}) || !AgentsSpent(&Budget{MaxAgents: 2, AgentsInvoked: 2}) {
		t.Fatal("a zero ceiling is unset; the ceiling spends at the count")
	}
	if got := AgentsDigest(Budget{MaxAgents: 3}); got != "budget-exceeded: maxAgents (3) reached" {
		t.Fatalf("digest %q", got)
	}
	if ParallelismLimit(nil) != 0 || ParallelismLimit(&Budget{MaxParallelMembers: -1}) != 0 || ParallelismLimit(&Budget{MaxParallelMembers: 4}) != 4 {
		t.Fatal("limit")
	}
	if err := RefuseSpentParallelism(2, 1); err != nil {
		t.Fatal(err)
	}
	if err := RefuseSpentParallelism(2, 2); !errors.Is(err, contract.ErrMaxParallelMembers) {
		t.Fatalf("a spent cap is the retryable refusal, got %v", err)
	}
}

func TestEscalationRules(t *testing.T) {
	if EscalationOf(Link{}) != EscalateToPerson || EscalationOf(Link{Caused: true}) != EscalateToParent {
		t.Fatal("a root escalates to a person, a member to its parent")
	}
	if InvokeInitiationID("scout") != "invoke:scout" || MemberEscalationInputID("m-1") != "escalate:m-1" {
		t.Fatal("ids are stable")
	}
	if Bounded("abcdef", 3) != "abc" || Bounded("ab", 3) != "ab" {
		t.Fatal("bounded")
	}
}

func TestDescendsFromWalksUpByParentID(t *testing.T) {
	root := Link{ID: "r"}
	mid := Link{ID: "m", Caused: true, ParentID: "r"}
	leaf := Link{ID: "l", Caused: true, ParentID: "m"}
	parent := func(id string) (Link, bool, error) {
		for _, l := range []Link{root, mid} {
			if l.ID == id {
				return l, true, nil
			}
		}
		return Link{}, false, nil
	}
	if ok, err := DescendsFrom(leaf, "r", parent); err != nil || !ok {
		t.Fatalf("a grandchild descends from the root: %v %v", ok, err)
	}
	if ok, _ := DescendsFrom(leaf, "elsewhere", parent); ok {
		t.Fatal("an unrelated ancestor is not reached")
	}
}

func TestBuildTreeNestsByParentID(t *testing.T) {
	tree := BuildTree(Node{ID: "r", Projection: contract.Projection{Name: "r"}}, []Node{
		{ID: "a", ParentID: "r", Projection: contract.Projection{Name: "a"}},
		{ID: "b", ParentID: "a", Projection: contract.Projection{Name: "b"}},
	})
	if len(tree.Members) != 1 || tree.Members[0].Name != "a" || tree.Members[0].Members[0].Name != "b" {
		t.Fatalf("got %+v", tree)
	}
}

func TestPathIsCopiedOnExtension(t *testing.T) {
	p := NewPath("a")
	q := p.With("b")
	if p.Contains("b") || !q.Contains("a") || !q.Contains("b") {
		t.Fatal("With must not alter the original")
	}
}

func TestCodeForClassifiesEveryRefusal(t *testing.T) {
	cases := map[error]cqrs.ErrorCode{
		contract.ErrWrongToken:             cqrs.CodeUnauthorized,
		contract.ErrMaxParallelMembers:     cqrs.CodeConflict,
		contract.ErrOutOfScope:             cqrs.CodeForbidden,
		contract.ErrCoordinatorCycle:       cqrs.CodeForbidden,
		contract.ErrCannotCloseHumanRoot:   cqrs.CodeForbidden,
		errors.New("something unexpected"): cqrs.CodeInternal,
	}
	for err, want := range cases {
		if got := CodeFor(err); got != want {
			t.Errorf("CodeFor(%v) = %v, want %v", err, got, want)
		}
	}
}
