package integration

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

// A Pipeline's maxTurnsPerRun is the ceiling on the model turns of ONE run (one
// signal or one message). The conversation snapshots it at creation, like every
// other piece of wiring, so a later edit re-wires only later conversations.
func TestPipelineMaxTurnsPerRunIsSnapshottedOntoTheConversation(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "tl-prof")
	mkSignalSource(t, "tl-src", "tl-sig", "")
	mkPipeline(t, "tl-pipe", []string{"tl-src"}, nil, "tl-prof")
	var p agentopsv1alpha1.Pipeline
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "tl-pipe"}, &p); err != nil {
		t.Fatal(err)
	}
	p.Spec.MaxTurnsPerRun = 4
	if err := k8sClient.Update(ctx, &p); err != nil {
		t.Fatal(err)
	}
	reconcilePipeline(t, "tl-pipe")
	srv := apiServer()

	if rec := taskSignal(t, srv, "tl-src", "tl-1", "work", nil); rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	conv := onlyConv(t, "tl-prof")
	if conv.Spec.TurnLimit != 4 {
		t.Fatalf("the conversation must snapshot maxTurnsPerRun as turnLimit, got %d", conv.Spec.TurnLimit)
	}

	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "tl-pipe"}, &p); err != nil {
		t.Fatal(err)
	}
	p.Spec.MaxTurnsPerRun = 99
	if err := k8sClient.Update(ctx, &p); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: conv.Name}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.TurnLimit != 4 {
		t.Fatalf("editing the Pipeline must not move a conversation already created, got %d", got.Spec.TurnLimit)
	}
}

func TestPipelineWithoutMaxTurnsPerRunImposesNoTurnLimit(t *testing.T) {
	mkProfile(t, "tl-prof-none")
	mkSignalSource(t, "tl-src-none", "tl-sig-none", "")
	mkPipeline(t, "tl-pipe-none", []string{"tl-src-none"}, nil, "tl-prof-none")
	reconcilePipeline(t, "tl-pipe-none")
	if rec := taskSignal(t, apiServer(), "tl-src-none", "tl-none-1", "work", nil); rec.Code != 202 {
		t.Fatalf("signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if conv := onlyConv(t, "tl-prof-none"); conv.Spec.TurnLimit != 0 {
		t.Fatalf("no maxTurnsPerRun means no turnLimit, got %d", conv.Spec.TurnLimit)
	}
}

// The addressed path (`/<pipeline> <task>`) is a second place a conversation is
// created, and it must snapshot the same ceiling.
func TestAddressedPipelineSnapshotsMaxTurnsPerRun(t *testing.T) {
	ctx := context.Background()
	mkProfile(t, "tl-prof-addr")
	mkChannel(t, "tl-addr-origin", "tl-addr-ta")
	mkChatSource(t, "tl-src-addr", "tl-addr-origin")
	mkPipeline(t, "tl-addr-pipe", []string{"tl-src-addr"}, nil, "tl-prof-addr")
	var p agentopsv1alpha1.Pipeline
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "tl-addr-pipe"}, &p); err != nil {
		t.Fatal(err)
	}
	p.Spec.MaxTurnsPerRun = 6
	if err := k8sClient.Update(ctx, &p); err != nil {
		t.Fatal(err)
	}
	reconcilePipeline(t, "tl-addr-pipe")

	rec := chatSignal(t, apiServer(), "tl-src-addr", "tl-addr-origin", "/tl-addr-pipe look into it")
	if rec.Code != 202 {
		t.Fatalf("addressed chat signal: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if conv := onlyConv(t, "tl-prof-addr"); conv.Spec.TurnLimit != 6 {
		t.Fatalf("an addressed conversation must snapshot maxTurnsPerRun too, got %d", conv.Spec.TurnLimit)
	}
}
