package commandbus

import (
	"context"
	"errors"
	"fmt"
)

// TaskReader is the one read HeldLeaseToken needs.
type TaskReader interface {
	GetTask(ctx context.Context, taskUID string) (Task, error)
}

// HeldClaim names a claim a record says is held: the task, the consumer the
// record says holds it and, for a state backend that is not user-readable, the
// lease token it stored. The kube backend stores no token — a Conversation's
// status is readable by anyone with read access to it, and a lease token is
// the bus's own credential — so RecordedToken is empty there and the token is
// resolved from the bus at the moment of use.
type HeldClaim struct {
	TaskUID       string
	Consumer      string
	RecordedToken string
}

// HeldLeaseToken reads claim's task from the bus and returns its current lease
// token, only after checking the task is still running, that the lease is held
// by the consumer the record names and, when the record stored a token, that
// it is still the current one. Anything else is ErrLeaseLost, so a stale
// report cannot settle, renew or fail a claim another consumer now holds.
//
// Residual race: the record is written after the bus claim is made. In that
// window a claim exists with no record (nothing to resolve, nothing to
// settle), and a consumer that lost its lease and re-claimed under the SAME
// name before the record caught up holds a token this call would hand back
// for the older run. The holder check narrows that to the same consumer
// re-claiming its own input, whose claim it is.
func HeldLeaseToken(ctx context.Context, bus TaskReader, claim HeldClaim) (string, error) {
	if claim.TaskUID == "" {
		return "", fmt.Errorf("no claim recorded: %w", ErrLeaseLost)
	}
	task, err := bus.GetTask(ctx, claim.TaskUID)
	if errors.Is(err, ErrNotFound) {
		return "", fmt.Errorf("claim %s is gone: %w", claim.TaskUID, ErrLeaseLost)
	}
	if err != nil {
		return "", fmt.Errorf("read claim %s: %w", claim.TaskUID, err)
	}
	return LeaseTokenOf(task, claim)
}

// LeaseTokenOf is HeldLeaseToken's check over a task already read.
func LeaseTokenOf(task Task, claim HeldClaim) (string, error) {
	lease := task.Lease
	switch {
	case task.State != StateRunning || lease == nil:
		return "", fmt.Errorf("claim %s is not running: %w", task.UID, ErrLeaseLost)
	case claim.Consumer != "" && lease.Holder != claim.Consumer:
		return "", fmt.Errorf("claim %s is held by another consumer: %w", task.UID, ErrLeaseLost)
	case claim.RecordedToken != "" && lease.Token != claim.RecordedToken:
		return "", fmt.Errorf("claim %s was re-leased: %w", task.UID, ErrLeaseLost)
	}
	return lease.Token, nil
}
