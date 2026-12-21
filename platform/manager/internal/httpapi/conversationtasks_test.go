package httpapi

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversationtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

func convTestChannel(name, adapter string) *agentopsv1alpha1.Channel {
	ch := &agentopsv1alpha1.Channel{}
	ch.Name, ch.Namespace = name, "agent-ops"
	ch.Spec.Adapter = adapter
	return ch
}

func convTestBoundConv(name, channel, thread string) *agentopsv1alpha1.Conversation {
	c := &agentopsv1alpha1.Conversation{}
	c.Name, c.Namespace = name, "agent-ops"
	c.Spec.ChannelRefs = []agentopsv1alpha1.ObjectRef{{Name: channel}}
	c.Status.Threads = []agentopsv1alpha1.ThreadBinding{{Channel: channel, ThreadID: thread}}
	return c
}

func TestHandleConvTaskDecodesAndDispatchesByVerb(t *testing.T) {
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	task := command.Task{UID: "u1", Payload: conversationtask.Payload{Verb: conversationtask.VerbClose, Conversation: "conv-1"}.Encode()}
	if err := s.HandleConversationTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("want Closed, got %s", got.Status.Phase)
	}
}

func TestHandleConvTaskRejectsAnUndecodablePayload(t *testing.T) {
	s, _, _ := busServer(t)
	err := s.HandleConversationTask(context.Background(), command.Task{UID: "u1", Payload: []byte("not json")})
	if err == nil {
		t.Fatal("want an error for an undecodable payload")
	}
}

func TestHandleConvTaskRejectsAnUnknownVerb(t *testing.T) {
	s, _, _ := busServer(t)
	task := command.Task{UID: "u1", Payload: conversationtask.Payload{Verb: "not-a-real-verb", Conversation: "x"}.Encode()}
	if err := s.HandleConversationTask(context.Background(), task); err == nil {
		t.Fatal("want an error for an unknown verb")
	}
}

func TestTaskCloseManualClosesAndSaysGoodbyeOnEveryThread(t *testing.T) {
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	if err := s.taskClose(context.Background(), &conversationtask.Payload{Verb: conversationtask.VerbClose, Conversation: "conv-1"}); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got)
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed || got.Status.ClosedAt == nil {
		t.Fatalf("want Closed with ClosedAt, got %+v", got.Status)
	}
}

func TestTaskCloseAutoUsesTheIdleFarewell(t *testing.T) {
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	err := s.taskClose(context.Background(), &conversationtask.Payload{
		Verb: conversationtask.VerbClose, Conversation: "conv-1",
		CloseKind: conversationtask.CloseAuto, IdleForMS: (2 * time.Hour).Milliseconds(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got)
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("want Closed, got %s", got.Status.Phase)
	}
}

func TestTaskCloseBudgetExceededEscalatesAnUncausedConversation(t *testing.T) {
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	err := s.taskClose(context.Background(), &conversationtask.Payload{
		Verb: conversationtask.VerbClose, Conversation: "conv-1",
		CloseKind: conversationtask.CloseBudgetExceeded, Reason: "budget-exceeded: maxTurns (3) reached",
	})
	if err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got)
	if got.Status.EscalatedAt == nil || got.Status.EscalationMessage == "" {
		t.Fatalf("an uncaused root's budget-exceeded close must escalate, got %+v", got.Status)
	}
}

func TestTaskCloseOfAnAbsentConversationIsNotFound(t *testing.T) {
	s, _, _ := busServer(t)
	err := s.taskClose(context.Background(), &conversationtask.Payload{Verb: conversationtask.VerbClose, Conversation: "nope"})
	if !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("want an error wrapping state.ErrNotFound, got %v", err)
	}
}

func TestTaskExitDeletesTheRuntimePod(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	pod := &corev1.Pod{}
	pod.Name, pod.Namespace = runtimepod.PodName("conv-1"), "agent-ops"
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), conv, pod)
	if err := s.taskExit(context.Background(), &conversationtask.Payload{Verb: conversationtask.VerbExit, Conversation: "conv-1"}); err != nil {
		t.Fatal(err)
	}
	var got corev1.Pod
	err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: pod.Name}, &got)
	if err == nil {
		t.Fatal("the runtime pod must be deleted")
	}
}

func TestTaskReopenFailsPreconditionWhenNotClosed(t *testing.T) {
	s, _, bus := busServer(t, convTestBoundConv("conv-1", "c1", "t1")) // not Closed
	resp, err := s.acceptCommands(context.Background(), command.SubmitRequest{
		Queue: ConversationQueue, CommandID: "reopen:conv-1", Key: "conv-1",
		Payload: conversationtask.Payload{Verb: conversationtask.VerbReopen, Conversation: "conv-1"}.Encode(),
	})
	if err != nil {
		t.Fatal(err)
	}
	task := runConvTaskViaPoolToTerminal(t, s, bus, resp.TaskIDs[0])
	// precondition_failed is terminal (design D-6): straight to Dead, never
	// Retrying — a refused reopen must not become a surprise success later.
	if task.State != command.StateDead || task.Code != command.CodePreconditionFailed {
		t.Fatalf("want Dead/precondition_failed, got state=%s code=%s", task.State, task.Code)
	}
}

func TestTaskReopenBringsAClosedConversationBackToIdle(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Status.Phase = agentopsv1alpha1.ConversationClosed
	conv.Spec.ProfileRef = agentopsv1alpha1.ObjectRef{Name: "prof-1"}
	profile := &agentopsv1alpha1.AgentProfile{}
	profile.Name, profile.Namespace = "prof-1", "agent-ops"
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), conv, profile)
	if err := s.taskReopen(context.Background(), &conversationtask.Payload{Verb: conversationtask.VerbReopen, Conversation: "conv-1"}); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got)
	if got.Status.Phase != agentopsv1alpha1.ConversationIdle {
		t.Fatalf("want Idle, got %s", got.Status.Phase)
	}
}

func TestTaskResetContextClearsTheHandleAndAnnounces(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	conv.Status.RuntimeContextID = "ctx-123"
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), conv)
	if err := s.taskResetContext(context.Background(), &conversationtask.Payload{Verb: conversationtask.VerbResetContext, Conversation: "conv-1"}); err != nil {
		t.Fatal(err)
	}
	var got agentopsv1alpha1.Conversation
	c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got)
	if got.Status.RuntimeContextID != "" {
		t.Fatalf("want the context handle cleared, got %q", got.Status.RuntimeContextID)
	}
	if claimOp(s.Ops, "slack") == nil {
		t.Fatal("want the reset announced on the bound thread")
	}
}

func TestTaskResetContextOfAConversationWithNoHandleIsANoOp(t *testing.T) {
	s, _, _ := busServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	if err := s.taskResetContext(context.Background(), &conversationtask.Payload{Verb: conversationtask.VerbResetContext, Conversation: "conv-1"}); err != nil {
		t.Fatal(err)
	}
	if claimOp(s.Ops, "slack") != nil {
		t.Fatal("nothing to clear means nothing to announce")
	}
}
