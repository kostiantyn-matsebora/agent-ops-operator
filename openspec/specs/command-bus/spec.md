# command-bus Specification

## Purpose
The contract every backend for accepted work meets, the conformance suite
that defines it, and the one chart selector that picks a backend.

A command bus carries accepted work to a consumer, records what became of it,
and retries what failed. It is independent of the state store.

## Requirements

### Requirement: The bus is independent of the state store
The command bus SHALL be its own contract with its own backends and its own connection settings.

Its credential SHALL be its own where it has a server of its own, and SHALL be the credential of the state store's server where the chart shares that server with it, with the buckets still the bus's alone.

It SHALL add no collection to the state store's closed inventory. Every state backend SHALL be able to run with every bus backend.

The bus carries work. The conversation record in the state store stays the only
durable truth about what the work did.

#### Scenario: A kube-store install runs the bus
- **WHEN** an install selects the `kube` state backend and the `nats` bus backend
- **THEN** conversations stay Kubernetes objects and tasks flow through the bus

#### Scenario: The bus holds no conversation state
- **WHEN** the bus's whole record is lost
- **THEN** no conversation, input, run or signal is lost, and only task history and unfinished work are

### Requirement: A submit is durably accepted before it is acknowledged
A submit SHALL return success only after the bus has durably recorded the task.
A task whose submit returned success SHALL survive the restart of any manager
replica and the restart of the bus server.

A submit that cannot be recorded SHALL fail with `unavailable` and SHALL leave
no partial task.

#### Scenario: A restart after acknowledgement loses nothing
- **WHEN** a submit returns success and every manager replica then restarts before any consumer claims the task
- **THEN** the task is claimable after the restart and runs once to completion

#### Scenario: A failed submit leaves nothing behind
- **WHEN** the bus cannot record a task
- **THEN** the submit fails as `unavailable` and no task of that submit appears in the log

### Requirement: A submit is idempotent by command id
Every submit SHALL carry a command id. The command id is the deduplication
key. Every attempt of a task SHALL carry its own task uid, minted by the bus,
unique for the life of the log and never reused.

A submit whose command id the dedup rule suppresses SHALL succeed and SHALL
return the existing task. It SHALL create no second task.

#### Scenario: A repeated submit returns the same task
- **WHEN** a caller submits one command id twice while the first task is queued
- **THEN** the second submit succeeds, returns the first task's uid, and the queue holds one task

#### Scenario: Two attempts never share a task uid
- **WHEN** a task is retried twice
- **THEN** each attempt is recorded under its own task uid and all three share one command id

#### Scenario: Concurrent submits have one winner
- **WHEN** several replicas submit one command id at the same moment
- **THEN** exactly one task is created and every submit returns its uid

### Requirement: The dedup rule never records a failure as success
A command id SHALL be suppressed while its task is in any of these states:

| State of the latest task | Suppresses its id |
|---|---|
| queued | yes |
| retrying | yes |
| running | yes |
| dead, within its park cool-off | yes |
| succeeded, within the queue's dedup window | yes |
| succeeded, past the dedup window | no |
| dead, past its park cool-off | no |
| expired | no |

A failure SHALL NOT be recorded as a success. A dead task SHALL NOT suppress
its own recovery forever. After the park cool-off the id is released and the
same command id SHALL be resubmittable. The failed attempt's log entries
stay as history.

#### Scenario: A succeeded id is suppressed inside the window
- **WHEN** a command id succeeded one minute ago and the queue's dedup window is ten minutes
- **THEN** a resubmit is suppressed and returns the settled task

#### Scenario: A succeeded id is reusable after the window
- **WHEN** a command id succeeded and the dedup window has passed
- **THEN** a resubmit creates a new task

#### Scenario: A dead id is parked, then released
- **WHEN** a task exhausts its attempts and goes dead
- **THEN** a resubmit of its id inside the cool-off is suppressed, and the same resubmit after the cool-off creates a new task while the dead record remains

#### Scenario: A failure is not remembered as success
- **WHEN** every attempt of a task fails
- **THEN** no point in its life makes a resubmit return it as succeeded

### Requirement: Every queue is append-only
A queue SHALL be an append-only log. A message SHALL be appended once, when it
is submitted, and no entry SHALL ever be modified.

Everything that later happens to a message, whether claimed, failed, retried,
completed or dead, SHALL be a further entry appended to the log. The state of
a message SHALL be derived from its own entries, the last one deciding.

The position of an entry SHALL be assigned by the log on append.

A message's identity, its command id, SHALL be derived before the append and SHALL carry no order, and a task SHALL carry no sequence or order field.

A consumer SHALL keep no cursor: a message that was neither claimed nor acknowledged is offered again.

A message that settled as succeeded SHALL be removed from the log together with its entries. A message never consumed SHALL be retained up to the queue's retention (7 days by default) and then removed.

The bus SHALL remove no other entry and SHALL never remove an unsettled one. Duplicate suppression after a message settled SHALL rest on the queue's dedup window, not on a retained entry.

Reading a consumed task by its uid MAY report it as not found.

#### Scenario: Nothing is rewritten
- **WHEN** a task is submitted, claimed, fails retryably, is claimed again and completes
- **THEN** the log holds the original message entry unchanged plus appended entries for each step, and no entry was written twice

#### Scenario: A consumed message is removed
- **WHEN** a task completes successfully
- **THEN** its entries are removed from the log, and a resubmit of its command id within the dedup window is still suppressed

#### Scenario: An unconsumed message is kept for its retention
- **WHEN** a task is never claimed
- **THEN** it stays in the log until the queue's retention passes and is then removed

#### Scenario: A submit is one write
- **WHEN** a consumer claims a task the instant it becomes visible
- **THEN** the submit still succeeds, since it made no write after the append

#### Scenario: A reconnecting consumer is offered what it never acknowledged
- **WHEN** a consumer reconnects after reading messages it did not acknowledge
- **THEN** it is offered exactly the messages not acknowledged, in log order, and none that were acknowledged

#### Scenario: A consumed message is not recoverable
- **WHEN** a message is read by its uid after it settled as succeeded
- **THEN** the read MAY report it as not found

### Requirement: Every queue is FIFO and a retry keeps its place
A consumer SHALL claim the oldest eligible task of a queue first. A task is
eligible when it is queued or retrying with its backoff elapsed, and no
ordering rule below holds it back.

A retried task SHALL keep its original position in the queue. A retry never
queues behind tasks that were submitted after it.

#### Scenario: Oldest first
- **WHEN** three tasks of different keys are queued in order and one consumer claims three times
- **THEN** it receives them in submission order

#### Scenario: A retry keeps its position
- **WHEN** the oldest task fails once and is retrying while a newer task is queued
- **THEN** the retry is claimed before the newer task as soon as its backoff elapsed

### Requirement: A queue declares an ordering key and tasks sharing one are serialized
A queue SHALL declare how a task's ordering key is derived, or declare that it
has none.

- Tasks of one queue sharing a key SHALL be serialized.
- A task SHALL NOT be claimable until the previous task of its key has settled.
- Tasks of different keys SHALL be claimable in parallel.

A task has settled when it is succeeded, dead or expired.

The rule SHALL be enforced at claim time from the log. Partitioning is not
part of the contract and no behaviour SHALL depend on it.

#### Scenario: One key runs one task at a time
- **WHEN** four tasks share one key and four consumers claim at once
- **THEN** exactly one claim succeeds, and the next task of the key is claimable only after the previous settled

#### Scenario: Different keys run in parallel
- **WHEN** tasks of three different keys are queued and three consumers claim at once
- **THEN** all three claim succeed

#### Scenario: A dead task releases its key
- **WHEN** the running task of a key goes dead
- **THEN** the next task of that key becomes claimable

#### Scenario: An expired task releases its key
- **WHEN** a queued task of a key expires unclaimed
- **THEN** the next task of that key is not held back by it

### Requirement: A claim is a lease held in the log
A claim SHALL be an entry appended to the task's log carrying a claim token and a lease-until instant, appended conditionally on the last entry the claimant saw, so that of two simultaneous claims only one is appended.

A claim made by one replica SHALL be completable by another replica that presents the claim token.

A completion carrying a token that is not the latest claim's token SHALL be
refused and SHALL append nothing.

A lease that lapses SHALL return the task to the queue for redelivery without any write: the task reads as retryable once its lease has passed. The
lapsed lease SHALL count as one attempt that failed with the code
`unavailable`, since no consumer reported one.

A lease SHALL NOT live in the memory of one process.

On a hand-over queue (below) the lease is the acknowledgement: it runs the
queue's delivery TTL, and its lapse is a final failure, never a redelivery.

#### Scenario: A claim is completed on another replica
- **WHEN** replica A claims a task and replica B completes it with the claim token
- **THEN** the completion succeeds and the task is succeeded

#### Scenario: A stale token is refused
- **WHEN** a lease lapses, the task is claimed again, and the first claimant then completes it
- **THEN** the late completion is refused and the second claim stands

#### Scenario: A lapsed lease redelivers and counts
- **WHEN** a claimed task's lease passes with no completion
- **THEN** the task returns to the queue, its attempt count is one higher, the attempt is recorded as `unavailable`, and it is claimable again in its original position

### Requirement: Retry and backoff are owned by the bus
On a lease-and-retry queue the bus SHALL retry a failed attempt. Attempts SHALL be bounded. The delay
between attempts SHALL grow exponentially with jitter. Each queue SHALL declare
the maximum attempts and the backoff, and a kind of command MAY override them.

A consumer SHALL NOT schedule a retry. It reports the attempt's outcome with a
code from the closed vocabulary and the bus decides.

An attempt whose code is not retryable SHALL send the task straight to dead
without a retry. After the last attempt a retryable failure SHALL also send it
to dead.

#### Scenario: Backoff grows and then the task is dead
- **WHEN** a task whose queue allows three attempts fails retryably each time
- **THEN** the gaps between attempts grow, the third failure makes the task dead, and a dead-letter record exists

#### Scenario: An invalid command is never retried
- **WHEN** a consumer reports `invalid_command`
- **THEN** the task is dead after that one attempt

#### Scenario: A retry is never scheduled by the consumer
- **WHEN** a consumer reports a retryable code
- **THEN** the next attempt time is the bus's, derived from the declared backoff

### Requirement: A hand-over queue is read, acknowledged, then settled by the consumer
A queue MAY declare a delivery TTL, which makes it a hand-over queue. The bus SHALL offer such a queue's next messages without changing them (a peek: no claim, no lease, no entry).

It SHALL hand a message over on an acknowledgement by command id: a claim whose lease runs the delivery TTL, appended conditionally on the key's last entry, so that of two replicas acknowledging one message only one hands it over.

An acknowledgement SHALL be idempotent: one repeated within the TTL, or landing on another replica, SHALL return the existing hand-over and hand over nothing twice.

A message the queue holds but is not offering SHALL be refused as not offered, and one the queue does not hold as `not_found`.

A message that was acknowledged SHALL never be offered again. The consumer settles it, as done or failed. One with no report when the delivery TTL passes SHALL be failed.

A failure on a hand-over queue SHALL be final: the task goes dead with no retry, and its attempts and backoff do not apply.

#### Scenario: A peek changes nothing
- **WHEN** a consumer peeks a queue twice without acknowledging
- **THEN** both peeks list the same message, and the log holds no entry beyond the message

#### Scenario: Two replicas hand a message over once
- **WHEN** two replicas acknowledge one message at the same moment
- **THEN** exactly one hand-over is appended and both acknowledgements return it

#### Scenario: An acknowledged message is never offered again
- **WHEN** a message was acknowledged and its consumer is slow to report, within the delivery TTL
- **THEN** no peek offers it again

#### Scenario: No report fails the message
- **WHEN** an acknowledged message's delivery TTL passes with no report
- **THEN** the task is dead with its failure recorded, and it is not redelivered

#### Scenario: A reported failure is final
- **WHEN** a consumer reports an acknowledged message failed
- **THEN** the task is dead after that one attempt and is not retried

### Requirement: Failures use a closed code vocabulary
An attempt that does not succeed SHALL be reported with exactly one code. The
vocabulary is closed. Whether a code is retryable SHALL be derived from the
code alone and SHALL NOT be chosen by a consumer.

| Code | Retryable |
|---|---|
| `not_found` | no |
| `precondition_failed` | no |
| `forbidden` | no |
| `conflict` | yes |
| `unavailable` | yes |
| `invalid_command` | no |
| `internal` | yes |

A code outside the vocabulary SHALL be refused by the bus and recorded as
`internal`.

#### Scenario: Retryability follows the code
- **WHEN** a consumer reports `conflict` and then another task reports `not_found`
- **THEN** the first is retried and the second is dead

#### Scenario: An unknown code is not trusted
- **WHEN** a consumer reports a code the vocabulary does not name
- **THEN** the log records `internal` and the task follows the `internal` rule

### Requirement: A task is in one of six states
A task SHALL be in exactly one state. The states are:

| State | Meaning |
|---|---|
| `queued` | waiting for its first claim |
| `running` | claimed and inside its lease |
| `retrying` | failed an attempt and waiting out its backoff |
| `succeeded` | completed |
| `dead` | exhausted or non-retryable, its id parked |
| `expired` | its time to live passed before any claim |

`succeeded`, `dead` and `expired` are terminal.

#### Scenario: A task walks the states
- **WHEN** a task is submitted, claimed, fails retryably once, is claimed again and completes
- **THEN** the log shows queued, running, retrying, running and succeeded in that order

### Requirement: A kind may declare a time to live
A queue or a kind MAY declare a time to live for a task. A task still `queued`
or `retrying` past that instant SHALL become `expired` and SHALL NOT run. An
expired task SHALL NOT go dead and SHALL leave no dead-letter record.

A task already `running` SHALL NOT expire.

#### Scenario: A stale fire-and-forget task does not run
- **WHEN** a task with a one-minute time to live is still queued after one minute
- **THEN** it is `expired`, no consumer claims it, and no dead letter is recorded

#### Scenario: A running task is not expired
- **WHEN** a claimed task passes its time to live while running
- **THEN** it keeps running and settles by its own outcome

### Requirement: The log records every task and is bounded lossy telemetry
The bus SHALL keep, per task, the entries of its attempt chain. Together they SHALL carry:

- the command id and the task uid
- the invocation id
- `causedBy`
- the verb and the queue
- the ordering key
- the actor
- the enqueued instant
- the attempt number and the state
- the last error code and its message
- the lease, as claim token and lease-until

The log SHALL be bounded by a retention cap declared per queue, in age and in size. Past either cap the oldest settled entries SHALL be removed by the log's own limits.

The log SHALL be declared lossy telemetry. Its loss SHALL cost history and unfinished work, never conversation correctness.

Entries of a task that is not settled SHALL NOT be removed by the retention cap.

#### Scenario: Old settled records are trimmed
- **WHEN** a queue's settled records exceed its retention cap
- **THEN** the oldest settled records are removed and no unsettled record is

#### Scenario: A record carries its whole identity
- **WHEN** a task is read from the log
- **THEN** it names its command id, task uid, invocation id, verb, queue, key, actor, state and attempt

### Requirement: The log feed is gap-free and resumable
The bus SHALL offer a change feed over the log's entries. A consumer SHALL be able
to resume from a point it kept.

After resuming it SHALL observe every change made after that point, including
changes made while it was not consuming. Duplicate deliveries are permitted.
A gap is not.

Each event SHALL carry the task's derived state as of an entry. Events of one
task SHALL arrive in revision order.

A consumer whose point has been trimmed past SHALL be told to resync and
SHALL NOT be served a feed with a silent gap.

#### Scenario: No gap across a disconnect
- **WHEN** a consumer loses its feed while tasks change, then resumes from its kept point
- **THEN** it observes every change made during the disconnect

#### Scenario: A trimmed point is reported
- **WHEN** a consumer resumes from a point older than the log retains
- **THEN** it is told to resync and is not given a feed that skips changes

### Requirement: Dead letters are listed read-only
A dead task SHALL leave a dead-letter record carrying its log entries, its
last code and its message. The bus SHALL offer a read-only listing and a
read-only feed of dead letters.

Retention SHALL be capped by age and by size, oldest removed first. The bus
SHALL offer no retry action and no dismiss action on a dead letter.

#### Scenario: A dead task is listed
- **WHEN** a task goes dead
- **THEN** the dead-letter listing carries it with its code and message

#### Scenario: Retention is bounded by age and size
- **WHEN** dead letters exceed the age cap or the size cap
- **THEN** the oldest are removed until both caps hold

#### Scenario: No action exists on a dead letter
- **WHEN** a caller looks for a way to retry or dismiss a dead letter
- **THEN** the bus offers none, and recovery is a new submit of the command

### Requirement: Per-queue statistics are readable
The bus SHALL report, per queue, the depth, the in-flight count and the age of
the oldest waiting task.

| Statistic | Counts |
|---|---|
| depth | tasks `queued` or `retrying` |
| in-flight | tasks `running` |
| oldest age | the age of the oldest task counted in depth, zero when none |

#### Scenario: Statistics follow the queue
- **WHEN** a queue holds two queued tasks, one retrying and one running
- **THEN** its depth is three, its in-flight count is one and its oldest age is that of the oldest of the three

### Requirement: The queue inventory is closed and each queue declares itself
The bus SHALL serve exactly the queues of the closed inventory. A submit to a
queue outside it SHALL be refused as `invalid_command`. Adding a queue SHALL be
a contract change with a conformance scenario.

| Queue | Ordering key |
|---|---|
| `conv` | the root conversation of the `causedBy` tree |
| `out.<channel>` | the conversation |
| `in.signal` | the source and the signal's `initiationId` |

The `out.<channel>` queues SHALL declare four kinds, each a complete declaration of its own and each a hand-over queue: `stable` (replies and inputs, delivery TTL 10 minutes), `ephemeral` (acks and notices, 2 minutes), `topic` (`ensure-topic` and `close-topic`, 5 minutes) and `delete-conversation` (5 minutes).

A delivery TTL SHALL be declared per kind, never per adapter.

`in.signal` SHALL be a lease-and-retry queue, not a hand-over queue: 5 maximum attempts, backoff from 1 second to 30 seconds with jitter, no time to live.

Each queue SHALL declare:

- its ordering key, or that it has none
- its maximum attempts and its backoff, where it is a lease-and-retry queue
- its time to live, where one applies, and its delivery TTL, where it is a hand-over queue
- its log retention
- its dedup window and its park cool-off
- the most tasks of one invocation it allows in flight at once

#### Scenario: An unknown queue is refused
- **WHEN** a submit names a queue the inventory does not declare
- **THEN** it is refused as `invalid_command` and nothing is recorded

#### Scenario: A queue per channel
- **WHEN** a channel is wired
- **THEN** its operations flow through its own `out.<channel>` queue, keyed by conversation

#### Scenario: One channel's backlog does not delay another
- **WHEN** two channels of one adapter type are bound and one is unavailable
- **THEN** the other's operations are claimed and delivered without waiting

#### Scenario: in.signal retries before going dead
- **WHEN** an `in.signal` task fails retryably four times
- **THEN** its fifth attempt is its last, and a further retryable failure makes it dead

### Requirement: Delivery is at least once and handlers are idempotent
The bus SHALL deliver a task at least once. A handler SHALL be idempotent: a
second delivery of the same task SHALL leave the world as one delivery does.

#### Scenario: A redelivered task changes nothing twice
- **WHEN** a task's lease lapses after its handler already applied its effect and the task is delivered again
- **THEN** the second run observes the effect and completes without applying it again

### Requirement: Two backends, one contract
The bus SHALL ship two backends, `nats` and `memory`. Both SHALL pass every
scenario of the conformance suite. The `memory` backend is for tests and local
development only. Its tasks live in one process and do not survive its
restart. A production install SHALL select `nats`.

#### Scenario: The memory backend is not a production choice
- **WHEN** an install runs more than one manager replica with `memory`
- **THEN** the render is refused, because tasks claimed in one replica cannot be completed in another

### Requirement: Exactly one bus backend is selected, independently
The chart SHALL expose one selector, `commandBus.backend`, with the values
`nats` and `memory`. Its default is `nats`. It SHALL be independent of
`stateStore.backend`.

The render SHALL fail, naming the value, on a backend the chart does not know.

For `nats` an install whose state store is on `nats` SHALL by default use that state store's `nats` server and credential, with nothing configured. One whose state store is on `kube` SHALL by default render a dedicated server bundle.

It MAY instead render a dedicated server bundle, or be given the URL of a server in `commandBus.nats.url`. It SHALL NOT combine a dedicated bundle with a URL.

The manager SHALL learn its backend and its connection from the chart alone,
through variables of its own, and SHALL refuse to start on a backend it does
not implement.

#### Scenario: An unknown backend fails the render
- **WHEN** the selector names a backend the chart does not implement
- **THEN** the render fails and the message names the value

#### Scenario: A server must come from somewhere
- **WHEN** `nats` is selected with no bundle enabled and no server URL
- **THEN** the render fails naming both ways to supply a server

#### Scenario: The two selectors are independent
- **WHEN** `commandBus.backend` is changed
- **THEN** `stateStore.backend` and every state record are unchanged

### Requirement: The manager is not ready while the bus is unreachable
The manager SHALL report not ready while it cannot reach the bus. A replica
that cannot accept work durably SHALL NOT receive traffic that would need it.

Nothing except the manager SHALL talk to the bus server.

#### Scenario: A lost bus withdraws readiness
- **WHEN** a replica loses its connection to the bus server
- **THEN** its readiness fails until the connection is restored

#### Scenario: Components other than the manager never reach the bus
- **WHEN** an adapter, the console or a runtime pod tries to open a connection to the bus server
- **THEN** it is refused, and the credential is held by the manager alone

### Requirement: The conformance suite and the bench define the contract
There SHALL be one conformance suite, and every backend SHALL pass all of it
to be shipped. Every requirement in this capability SHALL be one or more
scenarios of the suite. A backend-specific scenario SHALL NOT exist.

The suite SHALL cover at minimum:

- ordering per key under parallel consumers
- idempotent submit
- dedup, park and release
- lease completion on a different replica
- lease lapse and redelivery
- dead-letter routing
- time-to-live expiry
- hand-over: peek without change, idempotent acknowledgement, final failure
- no entry written twice, and a submit that succeeds against a consumer claiming at once
- gap-free feed resume
- per-queue statistics

The suite SHALL be walked once per queue of the closed inventory. The bench
SHALL measure, per backend and per queue, the submit-to-complete latency, the
claims per second under parallel consumers and the bytes stored per task, and
SHALL report them on one table.

#### Scenario: A backend that fails one scenario is not shippable
- **WHEN** a backend passes every scenario but one
- **THEN** its build fails and the chart cannot select it

#### Scenario: Every queue is walked
- **WHEN** the suite runs
- **THEN** each scenario runs once for each queue of the closed inventory

#### Scenario: The bench reports every backend
- **WHEN** the bench runs
- **THEN** it reports the same measurements for `nats` and `memory`

### Requirement: The command processor exposes two contracts
The command processor is the `cqrs-command` module, the public face over
this bus. Its async path is the bus this spec contracts.

The command processor SHALL expose a sync contract `Send` and an async
contract `Post`. The caller SHALL choose the mode by which contract it
calls. There SHALL NOT be a mode argument and SHALL NOT be a mode flag on
the registration.

A command type SHALL be registered with one handler and an async delivery
policy (`command.Policy`: queue, the `Route` ordering-key extractor, attempts,
dedup window). `Send` SHALL ignore the policy. `Post` SHALL use it.

`Send` SHALL run the handler in the process that called it and SHALL return
the handler's typed result or refusal in the same call. It SHALL NOT use
the async transport and SHALL NOT create a task record.

`Send` is not recorded, so a repeated command id SHALL run its handler
again. A sync handler SHALL therefore be safe to run twice.

`Post` SHALL durably submit the command and SHALL return an execution
handle carrying the task uid. It SHALL answer once the
command is durably accepted, not once it is performed.

#### Scenario: A sync command returns the handler's result
- **WHEN** a command is sent with `Send` and its handler succeeds
- **THEN** the call returns the handler's typed result

#### Scenario: A sync command refuses in the call
- **WHEN** a command is sent with `Send` and its handler refuses it
- **THEN** the same call returns the refusal and no state changed

#### Scenario: A repeated sync command runs again
- **WHEN** a command is sent twice with `Send` under the same command id
- **THEN** its handler runs twice, and nothing deduplicates the second

#### Scenario: A sync command survives a transport outage
- **WHEN** the async transport cannot accept messages and a command is sent with `Send`
- **THEN** the command runs and returns its result

#### Scenario: An async command returns a trackable execution
- **WHEN** a command is posted with `Post`
- **THEN** the call returns an execution handle carrying the task uid

#### Scenario: The caller chooses by contract, not by argument
- **WHEN** a caller sends a command
- **THEN** the mode is the contract it called, and there is no argument or registration flag that changes it

### Requirement: The asynchronous delivery is unchanged
The async transport SHALL deliver a posted command as it does today:

- **regular.** Competing consumers, no ordering across keys.
- **convoy.** One consumer and one message in flight per key, keys in parallel.
- **hand-over.** An adapter reads with peek and acknowledge, a delivery TTL, no transport retry.

The requirements on task states and on the task log apply to the async
path only. A sync command is not a task and SHALL NOT appear in either.

#### Scenario: A convoy command is unchanged
- **WHEN** a command whose policy declares an ordering key is posted
- **THEN** the call answers once it is durably submitted, and the handler runs in the consumer pool, one at a time per key and in order

#### Scenario: A regular command is unchanged
- **WHEN** a command whose policy declares no ordering key is posted
- **THEN** the call answers once it is durably submitted, and the handler runs in the consumer pool with no ordering across keys

#### Scenario: A hand-over command is unchanged
- **WHEN** a hand-over command is posted
- **THEN** the message is read by an adapter, acknowledged, and reported done or failed, and the transport never redelivers it after the acknowledgement

### Requirement: An async execution is trackable to its status
The task uid `Post` returns SHALL be readable through the
task-status query. The HTTP accept's `202` and Location link are stated once
in the `cqrs-library` spec's requirement "The inbound HTTP transport is a
separate shared module" (`openspec/specs/cqrs-library/spec.md`).

#### Scenario: A task uid reads back through the task-status query
- **WHEN** an async command is posted and its task uid is read through the task-status query
- **THEN** the query returns the execution's task record

### Requirement: The conversation input family is durable and never dropped
An input is a person's message and SHALL NOT be derivable from anything else.
The bus SHALL keep an input until it is settled or its conversation is deleted.

An input SHALL NOT expire. A failed delivery SHALL be retried after a delay and
SHALL NOT end in the dead-letter drop.

A backend that does not keep messages across a restart SHALL declare that, and
SHALL NOT be offered for an install that serves more than one replica.

#### Scenario: A waiting input survives a restart
- **WHEN** an input is waiting and the bus and the manager both restart
- **THEN** the input is still waiting afterwards and is delivered once

#### Scenario: A waiting input does not expire
- **WHEN** an input stays unclaimed for longer than the retention of every other queue
- **THEN** it is still waiting and is delivered once the conversation can run it

#### Scenario: A failed delivery is retried and never dropped
- **WHEN** a claimed input is failed more times than any other queue allows
- **THEN** it is still waiting, redelivered after a delay

### Requirement: An input is not redelivered while its run may still be running
A claimed input SHALL NOT be delivered a second time while its run is still
allowed to be running. The wait before the bus redelivers a conversation's input
SHALL be longer than the longest run the runtime permits.

#### Scenario: A long run is not redelivered
- **WHEN** a run lasts longer than the ack wait of any other queue
- **THEN** its input is not delivered again before the run reports

#### Scenario: A pod that dies releases its input
- **WHEN** the pod running an input is gone
- **THEN** the input is failed with a delay and delivered again, without waiting for the redelivery wait

### Requirement: A claim can be scoped to one key
A backend SHALL offer a claim scoped to one key of a queue. It SHALL return
only that key's next message, and SHALL NOT return a message of another key.
While one of that key's messages is in flight it SHALL return nothing.

For the conversation input family the key is the conversation's name. The
claim and the purge below are scoped by that same key.

#### Scenario: A key-scoped claim ignores other keys
- **WHEN** keys A and B both have a waiting message and a claim is scoped to B
- **THEN** it returns B's message and A's stays waiting

#### Scenario: One message in flight per key
- **WHEN** a key's message is claimed and a second claim is scoped to the same key
- **THEN** the second claim returns nothing until the first is settled or failed

### Requirement: A submit is idempotent by its command id
A submit SHALL carry a command id. The bus SHALL create no second message for
a command id it already holds within its dedup window.

The id is the caller's idempotency key. A caller whose input has a
deterministic identity of its own SHALL use that identity.

The dedup window of the conversation input family SHALL outlast the longest
retry of a submit. A repeat after the window is not guaranteed to be caught.

#### Scenario: The same signal delivered twice leaves one input
- **WHEN** an input is submitted twice with one command id
- **THEN** one message is waiting and it is delivered once

#### Scenario: An input from a delivered signal uses its payload key
- **WHEN** a signal is delivered twice and each delivery submits the input derived from it
- **THEN** both submits carry the key of the input's stored payload as the command id, and one input is waiting

#### Scenario: An input with no signal behind it uses its own id
- **WHEN** an input is created by a command, an `invoke` or a member result
- **THEN** its command id is the input's own id, which is the same on every retry of that submit

#### Scenario: Different command ids are different inputs
- **WHEN** two inputs are submitted for one conversation with different command ids
- **THEN** both are waiting, in submit order

### Requirement: Deleting a conversation purges its inputs
Deleting a conversation SHALL discard the inputs still waiting for it and
remove its convoy queue.

The purge SHALL be scoped to that conversation's key. It SHALL NOT discard
another conversation's inputs.

Closing a conversation SHALL NOT discard its inputs.

A purge SHALL NOT record a success for any input it discards.

#### Scenario: Delete discards waiting inputs
- **WHEN** a conversation with two waiting inputs is deleted
- **THEN** its convoy queue no longer exists and neither input is reported as settled

#### Scenario: Delete leaves other conversations alone
- **WHEN** conversation A is deleted while conversation B has a waiting input
- **THEN** B's input is still waiting

#### Scenario: Close keeps waiting inputs
- **WHEN** a conversation with a waiting input is closed and then reopened
- **THEN** the input is still waiting and runs after the reopen
