package handler

import (
	"context"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// seedTraceReach builds a TraceReach over a fake client holding channels and
// conversations, ready for Allows.
func seedTraceReach(t *testing.T, channels []*agentopsv1alpha1.Channel, convs []*agentopsv1alpha1.Conversation) *TraceReach {
	t.Helper()
	builder := fake.NewClientBuilder().WithScheme(closeTestScheme(t))
	for _, ch := range channels {
		ch.Namespace = testNS
		builder = builder.WithObjects(ch)
	}
	for _, c := range convs {
		c.Namespace = testNS
		builder = builder.WithObjects(c)
	}
	c := builder.Build()
	return &TraceReach{Reader: c, Namespace: testNS, Conversations: newTestStore(c)}
}

func TestTraceReachAllowsAStateAccessAdapterEverywhere(t *testing.T) {
	t.Parallel()
	reach := seedTraceReach(t, nil, nil)
	if !reach.Allows(context.Background(), Subscriber{Adapter: "console", StateAccess: true}, "any-conversation-id") {
		t.Fatal("a stateAccess adapter must see every conversation, including one that does not exist")
	}
}

func TestTraceReachDeniesAnUnboundConversationToAnOrdinaryAdapter(t *testing.T) {
	t.Parallel()
	root := testConv("root-1")
	reach := seedTraceReach(t,
		[]*agentopsv1alpha1.Channel{testChannel("tg-main", "telegram")},
		[]*agentopsv1alpha1.Conversation{root},
	)
	if reach.Allows(context.Background(), Subscriber{Adapter: "telegram"}, string(root.UID)) {
		t.Fatal("an adapter must not see a conversation none of its channels is bound to")
	}
}

func TestTraceReachAllowsAConversationBoundToTheAdaptersOwnChannel(t *testing.T) {
	t.Parallel()
	root := testConv("root-1")
	root.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "tg-main"}}
	reach := seedTraceReach(t,
		[]*agentopsv1alpha1.Channel{testChannel("tg-main", "telegram")},
		[]*agentopsv1alpha1.Conversation{root},
	)
	if !reach.Allows(context.Background(), Subscriber{Adapter: "telegram"}, string(root.UID)) {
		t.Fatal("an adapter must see a conversation bound to its own channel")
	}
}

func TestTraceReachAllowsAChannelOfAnotherAdapterToNoOne(t *testing.T) {
	t.Parallel()
	root := testConv("root-1")
	root.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "tg-main"}}
	reach := seedTraceReach(t,
		[]*agentopsv1alpha1.Channel{testChannel("tg-main", "telegram")},
		[]*agentopsv1alpha1.Conversation{root},
	)
	if reach.Allows(context.Background(), Subscriber{Adapter: "slack"}, string(root.UID)) {
		t.Fatal("a channel naming a different adapter must grant that adapter nothing")
	}
}

// A Coordinator member binds no channel of its own (coordination-loop) — it
// is reached only by walking CausedBy up to the bound root.
func TestTraceReachAllowsACoordinatorMemberThroughItsRootsBoundChannel(t *testing.T) {
	t.Parallel()
	root := testConv("root-1")
	root.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "tg-main"}}
	member := testConv("member-1")
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: string(root.UID), Entry: "scout"}

	reach := seedTraceReach(t,
		[]*agentopsv1alpha1.Channel{testChannel("tg-main", "telegram")},
		[]*agentopsv1alpha1.Conversation{root, member},
	)
	if !reach.Allows(context.Background(), Subscriber{Adapter: "telegram"}, string(member.UID)) {
		t.Fatal("a member's trace must reach the root's own bound channel's adapter")
	}
}

// A grandchild — a member's own member — is reached the same way, any depth.
func TestTraceReachAllowsAGrandchildMember(t *testing.T) {
	t.Parallel()
	root := testConv("root-1")
	root.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: "tg-main"}}
	member := testConv("member-1")
	member.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: string(root.UID), Entry: "scout"}
	grandchild := testConv("grandchild-1")
	grandchild.Spec.CausedBy = &agentopsv1alpha1.Provenance{Parent: string(member.UID), Entry: "deeper"}

	reach := seedTraceReach(t,
		[]*agentopsv1alpha1.Channel{testChannel("tg-main", "telegram")},
		[]*agentopsv1alpha1.Conversation{root, member, grandchild},
	)
	if !reach.Allows(context.Background(), Subscriber{Adapter: "telegram"}, string(grandchild.UID)) {
		t.Fatal("a grandchild member's trace must still reach the root's bound channel's adapter")
	}
}

func TestTraceReachDeniesAnEmptyConversationID(t *testing.T) {
	t.Parallel()
	reach := seedTraceReach(t, nil, nil)
	if reach.Allows(context.Background(), Subscriber{Adapter: "telegram"}, "") {
		t.Fatal("an empty conversation id must never be allowed")
	}
}
