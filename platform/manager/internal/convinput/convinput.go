// Package convinput is the "in.conversation" queue's one wire vocabulary
// (design conversation-inputs-on-convoy-queues, D1-D2): a producer
// (internal/signalroute, internal/chat) builds a Payload and hands it to
// commandbus.Bus.Submit as opaque bytes, keyed on the conversation's own
// Name; the consumer (internal/httpapi's GET /work, via ClaimKey) decodes
// the same shape back.
//
// Its own package, mirroring internal/convtask's shape for the "conv"
// queue, so that internal/signalroute, internal/chat and internal/httpapi —
// none of which import one another in every direction — share ONE encoding
// rather than three.
package convinput

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/commandbus"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

// Queue is the one commandbus.Queue every Payload here travels on. Declared
// in commandbus.DefaultInventory (design D1-D2): no TTL, unbounded attempts
// (never dead-lettered), an ack wait past the runtime's own run limit.
const Queue = commandbus.Queue("in.conversation")

// Payload is the queue's one wire shape: the queued input itself, exactly as
// a runtime's work unit is built from it.
type Payload struct {
	Item state.InputItem `json:"item"`
}

// Encode marshals p for commandbus.SubmitRequest.Payload. Never fails — a
// struct of strings, a pointer-or-nil origin and a time — so callers compose
// it inline rather than carry an error only panic could ever reach.
func (p Payload) Encode() []byte {
	b, _ := json.Marshal(p)
	return b
}

// Decode is Encode's inverse, the claiming side's own entry point.
func Decode(raw []byte) (Payload, error) {
	var p Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return Payload{}, fmt.Errorf("convinput: decode: %w", err)
	}
	return p, nil
}

// ClaimOf is the claim inf records, for commandbus.HeldLeaseToken.
func ClaimOf(inf *state.InflightRun) commandbus.HeldClaim {
	return commandbus.HeldClaim{TaskUID: inf.TaskUID, Consumer: inf.Consumer, RecordedToken: inf.LeaseToken}
}

// HeldLease resolves, from the bus, the lease token of the claim inf records
// (commandbus.HeldLeaseToken). The kube backend keeps no token on the record,
// so every settle, renew and fail reads it here at the moment of use.
func HeldLease(ctx context.Context, bus commandbus.TaskReader, inf *state.InflightRun) (string, error) {
	token, err := commandbus.HeldLeaseToken(ctx, bus, ClaimOf(inf))
	if err != nil {
		return "", fmt.Errorf("convinput: resolve lease of run %s: %w", inf.RunID, err)
	}
	return token, nil
}

// Submit durably queues item on conversation's own key, deduped on
// commandID (design D9: the submit's idempotency key, a payload blob key
// for a signal-originated input whose own id is random, the input's own id
// everywhere else). A suppressed resubmit under the same commandID is not
// an error — Bus.Submit itself returns the task already current for it.
func Submit(ctx context.Context, bus commandbus.Bus, conversation, commandID string, item state.InputItem) (commandbus.Task, error) {
	if bus == nil {
		return commandbus.Task{}, fmt.Errorf("convinput: submit to %s: no command bus configured", conversation)
	}
	if conversation == "" || commandID == "" {
		return commandbus.Task{}, errors.New("convinput: submit: conversation and commandID are both required")
	}
	return bus.Submit(ctx, commandbus.SubmitRequest{
		Queue:     Queue,
		CommandID: commandbus.CommandID(commandID),
		Key:       commandbus.Key(conversation),
		Payload:   Payload{Item: item}.Encode(),
	})
}

// peekLimit bounds the single Peek call Waiting (and so Pending and
// PendingKeys) issues: a convoy queue offers at most ONE task per key at a
// time (commandbus.Bus's own Peek doc comment — "no earlier task of its key
// is unsettled"), so this is a cap on how many DISTINCT conversations' own
// head-of-queue input one read can see across the whole install, never on
// how many inputs any one conversation holds. A conversation whose own
// input is queued BEHIND an earlier, still-unsettled one of its own key
// stays invisible to Peek, Waiting, Pending and PendingKeys until that one
// settles — intentional for those four, which only ever need to know
// whether a conversation has MORE work waiting, not every item of it. All
// is the one function that closes this for the caller that cannot accept
// it (commandbus.KeyLister, where a backend offers it).
const peekLimit = 2000

// Waiting returns the queued inputs Peek can see for conversation's own
// key — at most one, for the reason peekLimit's comment gives. A nil bus
// (a test wiring none) answers none, never an error.
func Waiting(ctx context.Context, bus commandbus.Bus, conversation string) ([]state.InputItem, error) {
	if bus == nil {
		return nil, nil
	}
	tasks, err := bus.Peek(ctx, Queue, peekLimit)
	if err != nil {
		return nil, fmt.Errorf("convinput: peek %s: %w", Queue, err)
	}
	return decodeItems(tasks, commandbus.Key(conversation))
}

// All returns every still-live queued input of conversation's own key, not
// only the head Waiting can see — through commandbus.KeyLister when bus
// implements it, falling back to Waiting's own head-only view otherwise
// (a backend with no narrower listing to offer, per KeyLister's own
// contract). releaseInputBlobs is why this exists: a blob behind an
// unsettled head must be seen before Purge discards the whole key, not on
// some later pass that a conversation about to be deleted will never get
// (design conversation-inputs-on-convoy-queues, D10). A nil bus (a test
// wiring none) answers none, never an error.
func All(ctx context.Context, bus commandbus.Bus, conversation string) ([]state.InputItem, error) {
	if bus == nil {
		return nil, nil
	}
	lister, ok := bus.(commandbus.KeyLister)
	if !ok {
		return Waiting(ctx, bus, conversation)
	}
	key := commandbus.Key(conversation)
	tasks, err := lister.ListKey(ctx, Queue, key)
	if err != nil {
		return nil, fmt.Errorf("convinput: list key %s on %s: %w", conversation, Queue, err)
	}
	return decodeItems(tasks, key)
}

// decodeItems decodes the payload of every task of key, in the order given.
func decodeItems(tasks []commandbus.Task, key commandbus.Key) ([]state.InputItem, error) {
	items := make([]state.InputItem, 0, len(tasks))
	for i := range tasks {
		t := &tasks[i]
		if t.Key != key {
			continue
		}
		p, err := Decode(t.Payload)
		if err != nil {
			return nil, fmt.Errorf("convinput: decode task %s: %w", t.UID, err)
		}
		items = append(items, p.Item)
	}
	return items, nil
}

// Pending reports whether conversation's own key currently offers a queued,
// not-yet-claimed input — the boolean half of design D5's phase and
// capacity derivation. A positive is exact; see Waiting's own comment for
// why a negative proves nothing about a SECOND input stacked behind one
// already running (the caller already holds that signal separately, as the
// conversation record's own Inflight).
func Pending(ctx context.Context, bus commandbus.Bus, conversation string) (bool, error) {
	items, err := Waiting(ctx, bus, conversation)
	return len(items) > 0, err
}

// PendingKeys is Pending, computed ONCE for every conversation with a
// pending head-of-queue input, rather than one Peek call per conversation —
// for a caller that must judge many conversations in one pass (httpapi's
// runtimeSlots, the conversation reconciler's own admission/phase loop). A
// nil bus answers an empty, non-nil map, never an error.
func PendingKeys(ctx context.Context, bus commandbus.Bus) (map[string]bool, error) {
	keys := map[string]bool{}
	if bus == nil {
		return keys, nil
	}
	tasks, err := bus.Peek(ctx, Queue, peekLimit)
	if err != nil {
		return nil, fmt.Errorf("convinput: peek %s: %w", Queue, err)
	}
	for i := range tasks {
		keys[string(tasks[i].Key)] = true
	}
	return keys, nil
}

// Dead lists the inputs of conversation that dead-lettered, oldest first: the
// tasks the bus gave up on after the family's last attempt, whether a consumer
// reported each one or its lease simply lapsed. It reads the queue's dead
// letters and keeps the conversation's own key, so a nil bus answers none.
func Dead(ctx context.Context, bus commandbus.Bus, conversation string) ([]commandbus.Task, error) {
	if bus == nil {
		return nil, nil
	}
	all, err := bus.DeadLetters(ctx, Queue)
	if err != nil {
		return nil, fmt.Errorf("convinput: dead letters of %s: %w", Queue, err)
	}
	key := commandbus.Key(conversation)
	var dead []commandbus.Task
	for i := range all {
		if all[i].Key == key {
			dead = append(dead, all[i])
		}
	}
	return dead, nil
}

// ReadyIn reports how long until conversation's head input becomes claimable
// when it is not claimable now: a claim still held (its lease runs out), or a
// failed attempt waiting out its delay. ok is false when nothing is held or
// delayed, so the head is claimable already or there is no input at all.
//
// The bus writes no event when time alone makes an input claimable again. A
// conversation reconciled while its head was held or delayed, with no pod to
// claim it, reads "nothing pending" and is never woken again, so the caller
// schedules its own revisit for exactly this moment. A bus that cannot list a
// key answers no schedule: the caller then has only its own events.
func ReadyIn(ctx context.Context, bus commandbus.Bus, conversation string, now time.Time) (wait time.Duration, ok bool, err error) {
	lister, canList := bus.(commandbus.KeyLister)
	if !canList {
		return 0, false, nil
	}
	tasks, err := lister.ListKey(ctx, Queue, commandbus.Key(conversation))
	if err != nil {
		return 0, false, fmt.Errorf("convinput: list key %s on %s: %w", conversation, Queue, err)
	}
	if len(tasks) == 0 {
		return 0, false, nil
	}
	head := tasks[0]
	var at time.Time
	switch head.State {
	case commandbus.StateRunning:
		if head.Lease != nil {
			at = head.Lease.Until
		}
	case commandbus.StateRetrying:
		at = head.NotBefore
	case commandbus.StateQueued, commandbus.StateSucceeded, commandbus.StateDead, commandbus.StateExpired:
	}
	if !at.After(now) {
		return 0, false, nil
	}
	return at.Sub(now), true, nil
}
