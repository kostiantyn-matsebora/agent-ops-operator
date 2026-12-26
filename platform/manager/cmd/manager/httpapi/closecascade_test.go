// async-command-bus design D-7, task 5.3: closeCascadeCommands' own
// end-to-end effect, beyond the pure ordering conversationtask.CloseMemberRequests
// already pins (internal/conversationtask/cascade_test.go).
package httpapi

import (
	"context"
	"testing"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
)

func closeCascadeMember(name, parent string) *agentopsv1alpha1.Conversation {
	m := &agentopsv1alpha1.Conversation{}
	m.Name, m.Namespace = name, "agent-ops"
	m.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: parent, Entry: "worker"}
	return m
}

// closeCascadeCommands lists the TARGET's own subtree and builds one
// CascadeMember task per LIVE descendant, deepest-first, ahead of the
// caller's own rootReq — all sharing rootName as Key.
func TestCloseCascadeRequestsOrdersMembersBeforeTheRootAndSharesItsKey(t *testing.T) {
	root := convTestBoundConv("root-1", "c1", "t1")
	mid := closeCascadeMember("mid-1", "root-1")
	leaf := closeCascadeMember("leaf-1", "mid-1")
	s, _, _ := busServer(t, convTestChannel("c1", "slack"), root, mid, leaf)

	final := conversationtask.CloseCommand{Conversation: "root-1"}
	cmds, err := s.closeCascadeCommands(context.Background(), "root-1", "root-1", "because", final)
	if err != nil {
		t.Fatal(err)
	}
	if len(cmds) != 3 {
		t.Fatalf("want one command per conversation in the subtree (3), got %d", len(cmds))
	}
	names := make([]string, len(cmds))
	for i, c := range cmds {
		cc := c.(conversationtask.CloseCommand)
		if root := orRoot(cc); root != "root-1" {
			t.Fatalf("every cascade command must share the root's own name as ordering key, got %q", root)
		}
		names[i] = cc.Conversation
	}
	if names[len(names)-1] != "root-1" {
		t.Fatalf("the root's own command must be last, got %v", names)
	}
	pos := map[string]int{}
	for i, n := range names {
		pos[n] = i
	}
	if pos["leaf-1"] >= pos["mid-1"] {
		t.Fatalf("leaf-1 must precede its own parent mid-1, got %v", names)
	}
}

// orRoot is the ordering key a CloseCommand routes on.
func orRoot(c conversationtask.CloseCommand) string {
	if c.Root != "" {
		return c.Root
	}
	return c.Conversation
}
