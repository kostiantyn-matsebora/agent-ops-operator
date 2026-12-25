package memory

import (
	"context"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
)

func (h *handle) Submit(_ context.Context, req command.SubmitRequest) (command.Task, error) {
	return h.s.submit(req)
}

func (h *handle) Claim(ctx context.Context, queue command.Queue, consumerID string) (command.Task, error) {
	return h.s.claim(ctx, queue, consumerID)
}

func (h *handle) Settle(_ context.Context, taskUID, leaseToken string) error {
	return h.s.settle(taskUID, leaseToken)
}

func (h *handle) Fail(_ context.Context, taskUID, leaseToken string, code command.ErrorCode, detail string) error {
	return h.s.fail(taskUID, leaseToken, code, detail)
}

func (h *handle) GetTask(_ context.Context, taskUID string) (command.Task, error) {
	return h.s.getTask(taskUID)
}

func (h *handle) DeadLetters(_ context.Context, queue command.Queue) ([]command.Task, error) {
	return h.s.deadLetters(queue)
}

func (h *handle) Running(_ context.Context, queues []command.Queue, after command.CommandID) ([]command.Task, error) {
	return h.s.running(queues, after), nil
}

func (h *handle) Feed(ctx context.Context, resume command.Sequence) (<-chan command.TaskEvent, error) {
	return h.s.feed(ctx, resume), nil
}

func (h *handle) Stats(_ context.Context, queue command.Queue, kind command.Kind) (command.QueueStats, error) {
	return h.s.stats(queue, kind)
}

func (h *handle) Peek(_ context.Context, queue command.Queue, limit int) ([]command.Task, error) {
	return h.s.peek(queue, limit), nil
}

func (h *handle) Acknowledge(_ context.Context, queue command.Queue, id command.CommandID, holder string) (command.Task, error) {
	return h.s.acknowledge(queue, id, holder)
}

// ClaimKey hands out the next message of key on queue and never another key's.
func (h *handle) ClaimKey(ctx context.Context, queue command.Queue, key command.Key, consumerID string) (command.Task, error) {
	return h.s.claimKey(ctx, queue, key, consumerID)
}

// Purge discards key's unsettled messages on queue with no success recorded.
func (h *handle) Purge(_ context.Context, queue command.Queue, key command.Key) error {
	h.s.purge(queue, key)
	return nil
}

// WaitingKey lists key's unsettled messages on queue, a read that changes nothing.
func (h *handle) WaitingKey(_ context.Context, queue command.Queue, key command.Key, limit int) ([]command.Task, error) {
	return h.s.waitingKey(queue, key, limit), nil
}

var (
	_ command.KeyClaimer = (*handle)(nil)
	_ command.KeyWaiter  = (*handle)(nil)
)
