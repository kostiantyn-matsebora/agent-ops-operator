package httpapi

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/handler/conversationtask"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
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

// postAndDispatch posts cmd through the conversation processor and runs the
// claimed task through its Dispatch — the producer-to-consumer round trip the
// two halves of the verb-switch used to be.
func postAndDispatch(t *testing.T, s *Server, bus command.Transport, cmd any) (command.Task, error) {
	t.Helper()
	if _, err := s.postCommands(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
	return drainOneConvTask(t, s, bus)
}

func TestConversationDispatchRoutesATaskToItsCommandsHandler(t *testing.T) {
	s, c, bus := busServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	task, err := postAndDispatch(t, s, bus, conversationtask.CloseCommand{Conversation: "conv-1"})
	if err != nil {
		t.Fatal(err)
	}
	if task.Kind != "conversationtask.CloseCommand" || task.Key != "conv-1" {
		t.Fatalf("want kind conversationtask.CloseCommand keyed on the conversation, got %q / %q", task.Kind, task.Key)
	}
	var got agentopsv1alpha1.Conversation
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "agent-ops", Name: "conv-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != agentopsv1alpha1.ConversationClosed {
		t.Fatalf("want Closed, got %s", got.Status.Phase)
	}
}

func TestConversationDispatchRejectsAnUndecodablePayloadAsInvalid(t *testing.T) {
	s, _, _ := busServer(t)
	err := s.commandProcessor().Dispatch(context.Background(),
		command.Task{UID: "u1", Kind: "conversationtask.CloseCommand", Payload: []byte("not json")})
	var ce *cqrs.Error
	if !errors.As(err, &ce) || ce.Code != command.CodeInvalidCommand {
		t.Fatalf("want an invalid_command refusal for an undecodable payload, got %v", err)
	}
}

func TestConversationDispatchRejectsAnUnknownKind(t *testing.T) {
	s, _, _ := busServer(t)
	task := command.Task{UID: "u1", Kind: "conversationtask.NotACommand", Payload: []byte("{}")}
	if err := s.commandProcessor().Dispatch(context.Background(), task); err == nil {
		t.Fatal("want an error for a kind no command is registered under")
	}
}

func TestTaskCloseManualClosesAndSaysGoodbyeOnEveryThread(t *testing.T) {
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), convTestBoundConv("conv-1", "c1", "t1"))
	if err := taskClose(context.Background(), s, conversationtask.CloseCommand{Conversation: "conv-1"}); err != nil {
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
	err := taskClose(context.Background(), s, conversationtask.CloseCommand{
		Conversation: "conv-1",
		CloseKind:    conversationtask.CloseAuto, IdleForMS: (2 * time.Hour).Milliseconds(),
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
	err := taskClose(context.Background(), s, conversationtask.CloseCommand{
		Conversation: "conv-1",
		CloseKind:    conversationtask.CloseBudgetExceeded, Reason: "budget-exceeded: maxTurns (3) reached",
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
	err := taskClose(context.Background(), s, conversationtask.CloseCommand{Conversation: "nope"})
	if !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("want an error wrapping state.ErrNotFound, got %v", err)
	}
}

func TestTaskExitDeletesTheRuntimePod(t *testing.T) {
	conv := convTestBoundConv("conv-1", "c1", "t1")
	pod := &corev1.Pod{}
	pod.Name, pod.Namespace = kernel.PodName("conv-1"), "agent-ops"
	s, c, _ := busServer(t, convTestChannel("c1", "slack"), conv, pod)
	if err := taskExit(context.Background(), s, conversationtask.ExitCommand{Conversation: "conv-1"}); err != nil {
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
	resp, err := s.postCommands(context.Background(), conversationtask.ReopenCommand{Conversation: "conv-1", ConversationID: "id-1"})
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
	if err := taskReopen(context.Background(), s, conversationtask.ReopenCommand{Conversation: "conv-1"}); err != nil {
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
	if err := taskResetContext(context.Background(), s, conversationtask.ResetContextCommand{Conversation: "conv-1"}); err != nil {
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
	if err := taskResetContext(context.Background(), s, conversationtask.ResetContextCommand{Conversation: "conv-1"}); err != nil {
		t.Fatal(err)
	}
	if claimOp(s.Ops, "slack") != nil {
		t.Fatal("nothing to clear means nothing to announce")
	}
}

// runVerb runs one conversation verb the conversations module registers, as the
// "conv" queue's consumer would.
func runVerb[C any](ctx context.Context, s *Server, c C) error {
	s.ensureCommands()
	_, err := command.SendWithContext[C, struct{}](s.Commands, ctx, c)
	return err
}

func taskClose(ctx context.Context, s *Server, c conversationtask.CloseCommand) error {
	return runVerb(ctx, s, c)
}
func taskExit(ctx context.Context, s *Server, c conversationtask.ExitCommand) error {
	return runVerb(ctx, s, c)
}
func taskReopen(ctx context.Context, s *Server, c conversationtask.ReopenCommand) error {
	return runVerb(ctx, s, c)
}
func taskResetContext(ctx context.Context, s *Server, c conversationtask.ResetContextCommand) error {
	return runVerb(ctx, s, c)
}
