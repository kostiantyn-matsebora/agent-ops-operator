package chat

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/convinput"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// ReleaseTiming says how soon a failed input attempt is delivered again.
type ReleaseTiming int

const (
	// BackedOff waits out the queue's own declared backoff: the holder is alive
	// and said the run failed, so a retry that races straight back at whatever
	// broke it only repeats the failure.
	BackedOff ReleaseTiming = iota
	// Immediate makes the input claimable at once: the holder is gone, so there
	// is nobody a delay would give room to recover.
	Immediate
)

// AttemptFailure is why one attempt of a conversation's input failed.
type AttemptFailure struct {
	// Reason is the closed-ish word the input-consumer reported (`timeout`,
	// `cancelled`, `harness-exited`, `run-lost`), or the manager's own for a
	// pod that is gone.
	Reason string
	// Detail is free text kept on the bus task for a human reading it.
	Detail string
	Timing ReleaseTiming
}

// ReasonPodGone is the reason the conversation reconciler gives for a claim
// whose pod vanished: nothing reported it.
const ReasonPodGone = "pod-gone"

const finalRunSuffix = "-final"

// FailInputAttempt ends the held attempt of a conversation's input as failed
// (design conversation-inputs-on-convoy-queues, D6): it records the attempt as
// a failed run carrying its attempt number, hands the claim back to the bus,
// and — when that was the last attempt, so the bus dead-letters the input —
// records a final failed run and tells the person on every bound thread. The
// conversation stays open, so a reply can run again.
//
// It returns commandbus.ErrLeaseLost, writing nothing, when inf's claim is no
// longer the live one: the lease lapsed and another consumer holds the input,
// or an earlier call already ended it. The caller clears conv.Inflight itself.
//
// The runs are written before the bus is told, each under an id the attempt
// fixes, so a call repeated after a crash finds them recorded and records no
// second. The notice follows a successful bus write, so a lost race never
// announces a failure that did not happen. A crash between the two loses the
// notice and keeps the final run, visible in the console.
func (r *Router) FailInputAttempt(ctx context.Context, conv *state.ConversationRecord, inf *state.InflightRun, f AttemptFailure) error {
	task, err := r.heldTask(ctx, inf)
	if err != nil {
		return err
	}
	final := task.MaxAttempts > 0 && task.Attempt >= task.MaxAttempts
	phrase := reasonPhrase(f.Reason)
	if err := r.recordFailedRun(ctx, conv.Name, state.Run{
		RunID: fmt.Sprintf("%s-attempt-%d", inf.RunID, task.Attempt), Status: "failed",
		Result: attemptText(phrase, task),
		// The attempt is retried, so a Coordinator's parent must not be handed
		// "timed out, attempt 2 of 5" as the member's result: this marks the
		// run as owing the parent nothing. Only the final run (below) does.
		RoutedToParent: true,
	}, inf); err != nil {
		return err
	}
	if final {
		if err := r.recordFailedRun(ctx, conv.Name, state.Run{
			RunID: inf.RunID + finalRunSuffix, Status: "failed",
			Result: fmt.Sprintf("not run: %s on every one of %d attempts", phrase, task.MaxAttempts),
			Inputs: r.inputsOf(ctx, task),
		}, inf); err != nil {
			return err
		}
	}
	if err := r.failClaim(ctx, inf, f); err != nil {
		return err
	}
	if final {
		r.FanOutSend(ctx, conv, Warn(fmt.Sprintf(
			"⚠️ This message could not be processed: the run %s on each of %d attempts, so it was not run. "+
				"The conversation is still open — reply to try again.", phrase, task.MaxAttempts)))
	}
	return nil
}

// heldTask reads inf's claim and returns it only while it is the live one.
func (r *Router) heldTask(ctx context.Context, inf *state.InflightRun) (commandbus.Task, error) {
	if r.Bus == nil || inf == nil || inf.TaskUID == "" {
		return commandbus.Task{}, fmt.Errorf("no claim to fail: %w", commandbus.ErrLeaseLost)
	}
	task, err := r.Bus.GetTask(ctx, inf.TaskUID)
	if errors.Is(err, commandbus.ErrNotFound) {
		return commandbus.Task{}, fmt.Errorf("read claim %s: %w", inf.TaskUID, commandbus.ErrLeaseLost)
	}
	if err != nil {
		return commandbus.Task{}, fmt.Errorf("read claim %s: %w", inf.TaskUID, err)
	}
	if task.State != commandbus.StateRunning || task.Lease == nil || task.Lease.Token != inf.LeaseToken {
		return commandbus.Task{}, fmt.Errorf("claim %s is no longer held: %w", inf.TaskUID, commandbus.ErrLeaseLost)
	}
	return task, nil
}

func (r *Router) failClaim(ctx context.Context, inf *state.InflightRun, f AttemptFailure) error {
	detail := f.Reason
	if f.Detail != "" {
		detail += ": " + f.Detail
	}
	var err error
	if releaser, ok := r.Bus.(commandbus.Releaser); ok && f.Timing == Immediate {
		err = releaser.Release(ctx, inf.TaskUID, inf.LeaseToken, detail)
	} else {
		err = r.Bus.Fail(ctx, inf.TaskUID, inf.LeaseToken, commandbus.CodeUnavailable, detail)
	}
	if err != nil {
		return fmt.Errorf("fail claim %s (%s): %w", inf.TaskUID, f.Reason, err)
	}
	return nil
}

// recordFailedRun appends run, finished now and started when inf dispatched,
// unless the history already holds its id. Delivery is not tracked: the failure
// reaches the person as the one notice, not as an answer per attempt.
func (r *Router) recordFailedRun(ctx context.Context, name string, run state.Run, inf *state.InflightRun) error {
	key := state.Key(name)
	runs, err := r.Runs.List(ctx, key)
	if err != nil {
		return fmt.Errorf("read runs of %s: %w", name, err)
	}
	for i := range runs {
		if runs[i].RunID == run.RunID {
			return nil
		}
	}
	started, finished := inf.DispatchedAt, time.Now().UTC()
	run.StartedAt, run.FinishedAt = &started, &finished
	if err := r.Runs.Append(ctx, key, run); err != nil {
		return fmt.Errorf("record failed run %s of %s: %w", run.RunID, name, err)
	}
	return nil
}

// inputsOf renders the input the dead-lettered task carried as the record kept
// on the final run, so what the person said survives the task. Unreadable gives
// none: the notice and the failed run are still written.
func (r *Router) inputsOf(ctx context.Context, task commandbus.Task) []state.RecordedInput {
	payload, err := convinput.Decode(task.Payload)
	if err != nil {
		return nil
	}
	item := payload.Item
	text, labels := item.Payload, map[string]string(nil)
	if item.PayloadRef != "" && r.Blobs != nil {
		if blob, err := r.Blobs.Get(ctx, item.PayloadRef); err == nil {
			text, labels = blob.Payload, blob.Labels
		}
	}
	return []state.RecordedInput{item.Record(text, labels)}
}

// reasonPhrase is how a reason reads in a run's status text. A reason it does
// not know is shown as given: the vocabulary is open, and a runtime's own word
// beats a manager's guess.
func reasonPhrase(reason string) string {
	switch reason {
	case "timeout":
		return "timed out"
	case "cancelled":
		return "cancelled"
	case "harness-exited":
		return "harness exited"
	case "run-lost":
		return "run lost"
	case ReasonPodGone:
		return "runtime pod gone"
	default:
		return reason
	}
}

// attemptText is the status text of a failed attempt: "timed out, attempt 2 of
// 5". A queue with no ceiling has no "of".
func attemptText(phrase string, task commandbus.Task) string {
	if task.MaxAttempts <= 0 {
		return fmt.Sprintf("%s, attempt %d", phrase, task.Attempt)
	}
	return fmt.Sprintf("%s, attempt %d of %d", phrase, task.Attempt, task.MaxAttempts)
}
