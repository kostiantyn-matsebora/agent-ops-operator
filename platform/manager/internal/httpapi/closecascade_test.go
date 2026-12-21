// async-command-bus design D-7, task 5.3: closeCascadeRequests' own
// end-to-end effect, beyond the pure ordering conversationtask.CloseMemberRequests
// already pins (internal/conversationtask/cascade_test.go).
package httpapi

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversationtask"
)

func closeCascadeMember(name, parent string) *agentopsv1alpha1.Conversation {
	m := &agentopsv1alpha1.Conversation{}
	m.Name, m.Namespace = name, "agent-ops"
	m.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: parent, Entry: "worker"}
	return m
}

// closeCascadeRequests lists the TARGET's own subtree and builds one
// CascadeMember task per LIVE descendant, deepest-first, ahead of the
// caller's own rootReq — all sharing rootName as Key.
func TestCloseCascadeRequestsOrdersMembersBeforeTheRootAndSharesItsKey(t *testing.T) {
	root := convTestBoundConv("root-1", "c1", "t1")
	mid := closeCascadeMember("mid-1", "root-1")
	leaf := closeCascadeMember("leaf-1", "mid-1")
	s, _, _ := busServer(t, convTestChannel("c1", "slack"), root, mid, leaf)

	rootReq := command.SubmitRequest{
		Queue: ConversationQueue, CommandID: "root-task", Key: command.Key("root-1"),
		Payload: conversationtask.Payload{Verb: conversationtask.VerbClose, Conversation: "root-1"}.Encode(),
	}
	reqs, err := s.closeCascadeRequests(context.Background(), "root-1", "root-1", "because", rootReq)
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 3 {
		t.Fatalf("want one task per conversation in the subtree (3), got %d", len(reqs))
	}
	for _, r := range reqs {
		if r.Key != command.Key("root-1") {
			t.Fatalf("every cascade task must share the root's own name as Key, got %q", r.Key)
		}
	}
	names := make([]string, len(reqs))
	for i, r := range reqs {
		p, err := conversationtask.Decode(r.Payload)
		if err != nil {
			t.Fatal(err)
		}
		names[i] = p.Conversation
	}
	if names[len(names)-1] != "root-1" {
		t.Fatalf("the root's own request must be last, got %v", names)
	}
	pos := map[string]int{}
	for i, n := range names {
		pos[n] = i
	}
	if pos["leaf-1"] >= pos["mid-1"] {
		t.Fatalf("leaf-1 must precede its own parent mid-1, got %v", names)
	}
}
