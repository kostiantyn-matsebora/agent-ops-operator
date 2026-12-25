package trigger

import (
	"context"
	"fmt"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"
	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command/consumer"
)

// ConvQueue is the "conv" queue's consumer (async-command-bus task 5): it claims
// every conversation verb accepted onto the queue and dispatches it through the
// shared processor. It runs on every replica, never gated on the leader Lease
// the reconcilers use — moving this work off a leader-only path is the point.
type ConvQueue struct {
	// Transport is the command bus the queue lives on.
	Transport command.Transport
	// Commands dispatches a claimed task to its registered handler.
	Commands *command.Processor
}

// Start claims and dispatches until ctx ends.
func (t *ConvQueue) Start(ctx context.Context) error {
	pool, err := consumer.New(consumer.Config{
		Transport: t.Transport, Queue: command.QueueConversation, Handler: t.Commands.Dispatch,
		Concurrency: consumer.ConcurrencyFromEnv(), HandlerTimeout: consumer.HandlerTimeoutFromEnv(),
	})
	if err != nil {
		return fmt.Errorf("conv task consumer: %w", err)
	}
	return pool.Run(ctx)
}
