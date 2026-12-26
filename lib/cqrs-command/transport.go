// Package command is the command processor of the shared CQRS library: a
// CommandProcessor runs a command now in the calling process (Send) or
// later through the async transport (Post). This file holds the async
// transport extension point — the contract the memory transport and the
// NATS extension (cqrs-command-nats) implement. It is an extension point,
// not the library's public face: callers use the processor.
//
// Every queue is an append-only log (design D-2 of async-command-bus): a
// message is appended once at Submit, and a claim, a failure, a completion
// are further entries, never a rewrite. A task's state is folded from its
// own entries, the last one deciding, and its position in the queue is the
// one the log gave its message. That is what lets a claim made through one
// transport value complete through another: the lease token Claim hands
// back, not the transport value or any connection it holds, is the only
// credential Settle and Fail check. The transport never rewrites an entry.
// A consumed (succeeded) task is removed from the log with its entries, and
// is thereafter absent: GetTask reports ErrNotFound, and its command id
// stays suppressed for the queue's dedup window. Every other entry is
// retained by the log's own limits.
//
// The vocabulary (Queue, Key, CommandID, Kind, ErrorCode) is the shared
// cqrs core's, re-exported here as aliases (see aliases.go).
package command

import "context"

// SubmitRequest is what a producer hands Submit. Queue and Kind must resolve
// through DefaultInventory (see Resolve); CommandID and Key must both be
// non-empty — a queue with no real ordering key still needs one, because an
// empty Key would serialize every task in the queue against every other.
type SubmitRequest struct {
	Queue     Queue
	Kind      Kind
	CommandID CommandID
	Key       Key
	Payload   []byte
	// InvocationID tags a batch sharing one accept-time call (a console bulk
	// close, a cascade's member tasks): the per-invocation in-flight cap
	// (design D-5) counts running tasks by this field, within one Queue.
	// Empty means uncapped.
	InvocationID string
}

// Transport is the async delivery extension point every backend implements.
// A method takes no state beyond its arguments: nothing about *how* a task
// was claimed — which replica, which goroutine, which connection — is needed
// to Settle or Fail it, only the lease token Claim returned.
type Transport interface {
	// Submit durably accepts req and returns the task now current for its
	// CommandID: a fresh one, or the existing one when the submission is
	// suppressed (design D-4). Submit never blocks on anything but the
	// write itself — accept is cheap by contract (design D-9).
	Submit(ctx context.Context, req SubmitRequest) (Task, error)

	// Claim blocks until a task becomes claimable on queue or ctx is done,
	// then returns it with a fresh Lease. consumerID is recorded as the
	// Lease's Holder, for a human reading /state/tasks, and is never
	// consulted by Settle or Fail. Ties among equally-eligible tasks break
	// by log position, oldest first; a task whose Key names an earlier unsettled
	// task on the same queue is skipped until that one settles.
	Claim(ctx context.Context, queue Queue, consumerID string) (Task, error)

	// Settle marks taskUID succeeded. leaseToken must match the task's
	// current Lease.Token, or ErrLeaseLost — including a lease the backend
	// already reclaimed as lapsed, and a task already settled by an
	// earlier, duplicate completion. A handler sees ErrLeaseLost on Settle
	// exactly when at-least-once delivery handed it work already finished;
	// treating that as success rather than an error is the caller's job.
	Settle(ctx context.Context, taskUID string, leaseToken string) error

	// Fail records one failed attempt with code and detail. leaseToken is
	// checked exactly as Settle checks it. Retryability is derived from
	// code (ErrorCode.Retryable) — the caller never chooses it. Exhausting
	// the queue's declared attempts, or a non-retryable code on any
	// attempt, moves the task to Dead instead of back to Retrying.
	Fail(ctx context.Context, taskUID string, leaseToken string, code ErrorCode, detail string) error

	// GetTask reads one task by UID, or ErrNotFound. A lapsed lease or an
	// expired TTL is applied before the read, so the state returned is
	// never stale by more than the backend's own reaping.
	GetTask(ctx context.Context, taskUID string) (Task, error)

	// DeadLetters lists every dead task on queue, oldest first. An empty
	// queue lists across every queue. Dead tasks are kept in a log of their
	// own with its own limits (design D-2) — a backend may cap how far back
	// this reaches, never silently invent an entry.
	DeadLetters(ctx context.Context, queue Queue) ([]Task, error)

	// Running lists the tasks on any of queues that are Running under a lease
	// still in force, in log order: the set a consumer that lost its
	// connection (and possibly its replica) may still be holding. after is the
	// command id of the last entry the consumer acknowledged (design D-16):
	// only tasks whose message was appended after it, on any of queues, are
	// listed, and an id the log does not know (or "") lists every one, which
	// is the oldest unacknowledged entry onward. A lapsed lease is excluded --
	// Claim hands it out again. Each Task carries its current Lease, so a
	// replica that never made the claim can adopt it and Settle with the token.
	Running(ctx context.Context, queues []Queue, after CommandID) ([]Task, error)

	// Feed delivers a gap-free, resumable stream of TaskEvent across every
	// queue, resuming strictly after resume (the zero Sequence starts from
	// now, mirroring internal/state.Watch's empty-Revision convention). The
	// channel closes when ctx is done.
	Feed(ctx context.Context, resume Sequence) (<-chan TaskEvent, error)

	// Peek lists up to limit of the tasks of queue a consumer may be handed
	// next, oldest first, and changes nothing: no claim, no lease, no entry. A
	// task is offered when it is queued (or retrying with its backoff elapsed),
	// no earlier task of its key is unsettled, and its invocation is under its
	// cap. A task that was peeked and not acknowledged is simply offered again
	// (design D-17).
	Peek(ctx context.Context, queue Queue, limit int) ([]Task, error)

	// Acknowledge hands the message of command id on a hand-over queue (a
	// Declaration with DeliveryTTL) to holder: a claim whose lease runs the
	// declared DeliveryTTL, after which the message is never offered again and,
	// with no report by then, is failed. It is idempotent: a message already
	// acknowledged and still within its TTL comes back unchanged with its
	// Lease, so a retried acknowledgement, or one landing on another replica,
	// hands over nothing twice. ErrNotFound when the queue holds no such
	// message, ErrNotOffered when it exists but is not offered (blocked behind
	// an unfinished message of its key, backing off, or finished).
	Acknowledge(ctx context.Context, queue Queue, id CommandID, holder string) (Task, error)

	// Stats snapshots the counts for one (queue, kind) pair — the same pair
	// Resolve matches against DefaultInventory. kind is KindDefault for a
	// queue with no distinct kinds.
	Stats(ctx context.Context, queue Queue, kind Kind) (QueueStats, error)

	// Purge discards every unsettled message of one key on queue, and removes
	// the key's convoy queue. It is the one way a message leaves a queue
	// without being settled: a purge records NO success (a purge is not a
	// settle), so the command ids it removes are not suppressed afterwards and
	// a later Submit of one is a fresh task. It never touches another key, and
	// there is no whole-queue purge. A task of the key that is held under a
	// lease when it is purged is gone with the rest: its holder's Settle or
	// Fail then reports ErrNotFound. Purging a key with nothing on it is not an
	// error. A queue that cannot be purged by key (a regular queue, whose
	// messages share one subject) is ErrInvalidRequest.
	Purge(ctx context.Context, queue Queue, key Key) error
}

// Renewer is implemented by a Transport whose leases a long-running handler
// must extend. A holder calls Renew while it works; one that stops calling
// lets the lease lapse, and the task is delivered again. A backend with no
// such need need not implement it.
type Renewer interface {
	// Renew extends the live lease of a held task. A lease that lapsed or was
	// taken is ErrLeaseLost.
	Renew(ctx context.Context, taskUID string, leaseToken string) error
}

// KeyClaimer is implemented by a Transport that can hand out the next message
// of ONE key, where Claim hands out the next of any. A consumer that serves
// one key (a runtime pod's long poll for its own conversation) needs it:
// a Claim that returned another key's message would run it in the wrong place.
// It is an optional interface beside Renewer, so a backend with no such need
// need not implement it.
type KeyClaimer interface {
	// ClaimKey blocks until the next message of key on queue may be handed
	// out, or ctx is done, then returns it with a fresh Lease exactly as Claim
	// does. It NEVER returns a message of another key, and the ordering of the
	// key is Claim's own: a message is not handed out while an earlier one of
	// its key is unsettled. A queue with no per-key delivery (a regular queue)
	// is ErrInvalidRequest.
	ClaimKey(ctx context.Context, queue Queue, key Key, consumerID string) (Task, error)
}

// KeyWaiter is implemented by a Transport that can list the messages of ONE key
// still waiting for their settle. Peek cannot: it offers each key's head only,
// and a convoy queue's later messages are never offered until the head settles.
// A reader that needs to show or release what a key holds (the console's list
// of a conversation's queued inputs, the release of their payloads on delete)
// needs this read. It is an optional interface beside KeyClaimer.
type KeyWaiter interface {
	// WaitingKey lists up to limit of the key's unsettled messages on queue,
	// oldest first: queued, retrying and the one running under a lease (each
	// Task carries its State, so a caller tells the one in flight). It changes
	// nothing: no claim, no lease, no entry. A settled task (succeeded, dead,
	// expired) is not waiting. A key with nothing, and a queue that keeps no
	// per-key order (a regular queue), list nothing.
	WaitingKey(ctx context.Context, queue Queue, key Key, limit int) ([]Task, error)
}
