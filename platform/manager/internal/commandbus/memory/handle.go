package memory

import (
	"context"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
)

func (h *handle) Submit(_ context.Context, req commandbus.SubmitRequest) (commandbus.Task, error) {
	return h.s.submit(req)
}

func (h *handle) Claim(ctx context.Context, queue commandbus.Queue, consumerID string) (commandbus.Task, error) {
	return h.s.claim(ctx, queue, consumerID)
}

func (h *handle) Settle(_ context.Context, taskUID, leaseToken string) error {
	return h.s.settle(taskUID, leaseToken)
}

func (h *handle) Fail(_ context.Context, taskUID, leaseToken string, code commandbus.ErrorCode, detail string) error {
	return h.s.fail(taskUID, leaseToken, code, detail)
}

func (h *handle) Release(_ context.Context, taskUID, leaseToken, detail string) error {
	return h.s.release(taskUID, leaseToken, detail)
}

func (h *handle) Renew(_ context.Context, taskUID, leaseToken string) error {
	return h.s.renew(taskUID, leaseToken)
}

func (h *handle) LeaseDuration() time.Duration { return h.s.leaseDur() }

func (h *handle) GetTask(_ context.Context, taskUID string) (commandbus.Task, error) {
	return h.s.getTask(taskUID)
}

func (h *handle) DeadLetters(_ context.Context, queue commandbus.Queue) ([]commandbus.Task, error) {
	return h.s.deadLetters(queue)
}

func (h *handle) Running(_ context.Context, queues []commandbus.Queue, after commandbus.CommandID) ([]commandbus.Task, error) {
	return h.s.running(queues, after), nil
}

func (h *handle) Feed(ctx context.Context, resume commandbus.Sequence) (<-chan commandbus.TaskEvent, error) {
	return h.s.feed(ctx, resume), nil
}

func (h *handle) Stats(_ context.Context, queue commandbus.Queue, kind commandbus.Kind) (commandbus.QueueStats, error) {
	return h.s.stats(queue, kind)
}

func (h *handle) Peek(_ context.Context, queue commandbus.Queue, limit int) ([]commandbus.Task, error) {
	return h.s.peek(queue, limit), nil
}

func (h *handle) Acknowledge(_ context.Context, queue commandbus.Queue, id commandbus.CommandID, holder string) (commandbus.Task, error) {
	return h.s.acknowledge(queue, id, holder)
}

func (h *handle) Purge(_ context.Context, queue commandbus.Queue, key commandbus.Key) error {
	h.s.purgeKey(queue, key)
	return nil
}

func (h *handle) ClaimKey(ctx context.Context, queue commandbus.Queue, key commandbus.Key, consumerID string) (commandbus.Task, error) {
	return h.s.claimKey(ctx, queue, key, consumerID)
}

func (h *handle) ListKey(_ context.Context, queue commandbus.Queue, key commandbus.Key) ([]commandbus.Task, error) {
	return h.s.listKey(queue, key), nil
}
