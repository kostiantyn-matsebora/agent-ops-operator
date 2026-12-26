// Package inputqueue is a conversation's input queue: the durable convoy queue
// "in.conversation" on the command bus, one key per conversation (its Name),
// holding what a person or a machine said until a run has consumed it.
//
// It is the one place that knows an input is a bus message. A caller submits an
// input, reads what is waiting, claims the next one for a runtime pod and
// settles or holds it; none of them names the bus, the queue or the wire shape
// of a message.
//
// A message carries the whole InputItem, so a payload kept out of line travels
// as its PayloadRef and the blob stays where it is until the input is settled
// or its conversation is deleted. The queue is durable by declaration
// (command.QueueConversationInput is NeverDrop): the message is the only copy
// of a person's words once it is queued, and nothing but a settle or a purge
// removes it.
package inputqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	command "github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// waitingReadLimit bounds the waiting read of one conversation. A conversation
// that holds more than this many unsettled inputs reads as this many: the
// reads it serves (a phase, a card, a console list) need the head, never the
// whole backlog, and the backlog is itself capped by the admission ceiling.
const waitingReadLimit = 500

// holdCode is the failure code of an input put back for later. It is retried
// whatever its code (the queue never drops), and the backoff is its delay.
const holdCode command.ErrorCode = "unavailable"

// ErrNoBus is returned when the bus the queue was built over cannot serve the
// key-scoped reads and claims the queue needs.
var ErrNoBus = errors.New("inputqueue: the command bus has no key-scoped claim or waiting read")

// Queue is a conversation's input queue over a command bus.
type Queue struct {
	// Bus is the command bus. It must offer command.KeyClaimer and
	// command.KeyWaiter, which every shipped backend does.
	Bus command.Transport
	// Conversations is touched after a submit so the conversation's reconciler
	// wakes: the queue is not a record, so nothing else tells it an input came.
	Conversations state.Collection[state.ConversationRecord]
}

// Waiting is one unsettled input of a conversation with the bus's view of it.
type Waiting struct {
	Item state.InputItem
	Task command.Task
}

// Running reports whether the input is the one held under a lease.
func (w Waiting) Running() bool { return w.Task.State == command.StateRunning }

// Claimed is the input a claim handed out, with what settling it needs.
type Claimed struct {
	Item       state.InputItem
	TaskUID    string
	ClaimToken string
}

// Submit queues item for the conversation named conv under commandID, which is
// the submit's idempotency key: a second submit of the same id leaves one
// input. It then writes the record once, setting its last activity (the
// reconciler's wake-up) and applying edit when given.
func (q *Queue) Submit(ctx context.Context, conv string, commandID string, item state.InputItem, edit func(*state.ConversationRecord)) error {
	if q == nil {
		return errors.New("inputqueue: no queue is configured")
	}
	payload, err := encode(item)
	if err != nil {
		return err
	}
	if _, err = q.Bus.Submit(ctx, command.SubmitRequest{
		Queue:     command.QueueConversationInput,
		Kind:      command.KindDefault,
		CommandID: command.CommandID(commandID),
		Key:       command.Key(conv),
		Payload:   payload,
	}); err != nil {
		return fmt.Errorf("queue input %q for conversation %q: %w", item.ID, conv, err)
	}
	return q.wake(ctx, conv, edit)
}

// wake is the record write beside a submit.
func (q *Queue) wake(ctx context.Context, conv string, edit func(*state.ConversationRecord)) error {
	if q.Conversations == nil {
		return nil
	}
	_, err := state.Mutate(ctx, q.Conversations, state.Key(conv), func(rec *state.ConversationRecord) error {
		now := time.Now().UTC()
		rec.LastActivity = &now
		if edit != nil {
			edit(rec)
		}
		return nil
	})
	if errors.Is(err, state.ErrNotFound) {
		// The conversation was deleted under the submit. Its own purge may have
		// run before the message landed, and a name is reusable, so the message
		// must not wait for the next conversation that takes the name.
		return q.Purge(ctx, conv)
	}
	if err != nil {
		return fmt.Errorf("record the input queued for conversation %q: %w", conv, err)
	}
	return nil
}

// Waiting lists the conversation's unsettled inputs in order, the one running
// included. A nil queue holds nothing.
func (q *Queue) Waiting(ctx context.Context, conv string) ([]Waiting, error) {
	if q == nil {
		return nil, nil
	}
	kw, ok := q.Bus.(command.KeyWaiter)
	if !ok {
		return nil, ErrNoBus
	}
	tasks, err := kw.WaitingKey(ctx, command.QueueConversationInput, command.Key(conv), waitingReadLimit)
	if err != nil {
		return nil, fmt.Errorf("read the inputs waiting on conversation %q: %w", conv, err)
	}
	out := make([]Waiting, 0, len(tasks))
	for i := range tasks {
		item, decodeErr := decode(tasks[i].Payload)
		if decodeErr != nil {
			return nil, fmt.Errorf("conversation %q input %q: %w", conv, tasks[i].CommandID, decodeErr)
		}
		out = append(out, Waiting{Item: item, Task: tasks[i]})
	}
	return out, nil
}

// Pending counts the inputs queued and not yet claimed: waiting for a run, or
// put back and waiting out a delay. The one running is not pending.
func (q *Queue) Pending(ctx context.Context, conv string) (int, error) {
	waiting, err := q.Waiting(ctx, conv)
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range waiting {
		if !waiting[i].Running() {
			n++
		}
	}
	return n, nil
}

// Claim blocks until the conversation's next input may be handed out or ctx is
// done, and returns it under a lease. It never returns another conversation's
// input. ctx ending with nothing claimed is reported as ErrNothing.
func (q *Queue) Claim(ctx context.Context, conv, consumer string) (Claimed, error) {
	kc, ok := q.Bus.(command.KeyClaimer)
	if !ok {
		return Claimed{}, ErrNoBus
	}
	t, err := kc.ClaimKey(ctx, command.QueueConversationInput, command.Key(conv), consumer)
	if err != nil {
		if ctx.Err() != nil {
			return Claimed{}, ErrNothing
		}
		return Claimed{}, fmt.Errorf("claim the next input of conversation %q: %w", conv, err)
	}
	item, err := decode(t.Payload)
	if err != nil {
		// Put it back rather than hold it forever under a lease nobody can use.
		_ = q.Hold(ctx, t.UID, t.Lease.Token, err.Error())
		return Claimed{}, fmt.Errorf("conversation %q input %q: %w", conv, t.CommandID, err)
	}
	return Claimed{Item: item, TaskUID: t.UID, ClaimToken: t.Lease.Token}, nil
}

// ErrNothing is Claim's answer when its context ended with no input waiting.
var ErrNothing = errors.New("inputqueue: no input to claim")

// Read returns the input a claim holds, by its task, or false when the task is
// gone (settled, or purged with its conversation).
func (q *Queue) Read(ctx context.Context, taskUID string) (state.InputItem, bool, error) {
	t, err := q.Bus.GetTask(ctx, taskUID)
	if errors.Is(err, command.ErrNotFound) {
		return state.InputItem{}, false, nil
	}
	if err != nil {
		return state.InputItem{}, false, fmt.Errorf("read input task %q: %w", taskUID, err)
	}
	item, err := decode(t.Payload)
	return item, err == nil, err
}

// Settle ends a claimed input: it ran and its run is recorded. A lease already
// gone (a retried report, a purge) is the work already done, not an error.
func (q *Queue) Settle(ctx context.Context, taskUID, token string) error {
	err := q.Bus.Settle(ctx, taskUID, token)
	if errors.Is(err, command.ErrLeaseLost) || errors.Is(err, command.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("settle input task %q: %w", taskUID, err)
	}
	return nil
}

// Hold puts a claimed input back, to be handed out again after the queue's
// delay: its context is unreachable, or the pod that held it is gone. It never
// drops it. A lease already gone is the input already released.
func (q *Queue) Hold(ctx context.Context, taskUID, token, reason string) error {
	err := q.Bus.Fail(ctx, taskUID, token, holdCode, reason)
	if errors.Is(err, command.ErrLeaseLost) || errors.Is(err, command.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("hold input task %q: %w", taskUID, err)
	}
	return nil
}

// Purge discards every unsettled input of the conversation and its queue. It
// records no success, and frees the command ids it held.
func (q *Queue) Purge(ctx context.Context, conv string) error {
	if q == nil {
		return nil
	}
	if err := q.Bus.Purge(ctx, command.QueueConversationInput, command.Key(conv)); err != nil {
		return fmt.Errorf("purge the inputs of conversation %q: %w", conv, err)
	}
	return nil
}

// wireInput is the message body: an InputItem with a stable, tagged shape, so
// a record type's field names are not a stored format.
type wireInput struct {
	ID         string      `json:"id"`
	Type       string      `json:"type"`
	Agent      string      `json:"agent,omitempty"`
	Payload    string      `json:"payload,omitempty"`
	PayloadRef string      `json:"payloadRef,omitempty"`
	Origin     *wireOrigin `json:"origin,omitempty"`
	ReceivedAt time.Time   `json:"receivedAt"`
}

type wireOrigin struct {
	Kind       string `json:"kind"`
	Name       string `json:"name,omitempty"`
	Entry      string `json:"entry,omitempty"`
	SignalKind string `json:"signalKind,omitempty"`
	Sender     string `json:"sender,omitempty"`
}

func encode(item state.InputItem) ([]byte, error) {
	w := wireInput{
		ID: item.ID, Type: item.Type, Agent: item.Agent, Payload: item.Payload,
		PayloadRef: string(item.PayloadRef), ReceivedAt: item.ReceivedAt,
	}
	if o := item.Origin; o != nil {
		w.Origin = &wireOrigin{Kind: o.Kind, Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender}
	}
	b, err := json.Marshal(w)
	if err != nil {
		return nil, fmt.Errorf("encode input %q: %w", item.ID, err)
	}
	return b, nil
}

func decode(b []byte) (state.InputItem, error) {
	var w wireInput
	if err := json.Unmarshal(b, &w); err != nil {
		return state.InputItem{}, fmt.Errorf("decode an input message: %w", err)
	}
	item := state.InputItem{
		ID: w.ID, Type: w.Type, Agent: w.Agent, Payload: w.Payload,
		PayloadRef: state.Key(w.PayloadRef), ReceivedAt: w.ReceivedAt,
	}
	if o := w.Origin; o != nil {
		item.Origin = &state.InputOrigin{Kind: o.Kind, Name: o.Name, Entry: o.Entry, SignalKind: o.SignalKind, Sender: o.Sender}
	}
	return item, nil
}

// NeedsWorker reports whether a conversation has work that requires a runtime
// pod: something queued on its input queue, or something
// already running.
//
// THE ONE DEFINITION OF BUSY. Two callers depend on it meaning the same thing
// in both directions: the reconciler creates a pod when it is true and evicts an
// idle one when it is false, and `/exit` releases a pod only when it is false.
// Restating it on either side would let a conversation an operator was told is
// releasable be one the manager refuses to release — a disagreement that
// surfaces as a bug report about the cap, far from either definition.
//
// queued is the count of inputs waiting on the conversation's input queue, which
// is not part of the record: the caller reads it (inputqueue.Queue.Pending) and
// passes it in, so this stays a pure function of what it is given.
func NeedsWorker(c *state.ConversationRecord, queued int) bool {
	return queued > 0 || c.Inflight != nil
}

// Queued counts the inputs waiting on the conversation's input queue, for
// NeedsWorker. A queue that cannot be read counts as one waiting: every caller
// uses the answer to decide NOT to release, evict or close a pod, and a pod kept
// a little longer costs nothing a pod released under an input does not.
func Queued(ctx context.Context, q *Queue, name string) int {
	n, err := q.Pending(ctx, name)
	if err != nil {
		return 1
	}
	return n
}
