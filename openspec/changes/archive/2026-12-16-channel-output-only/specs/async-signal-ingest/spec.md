## MODIFIED Requirements

### Requirement: Signal ingest is one command on the `in.signal` queue

`POST /signal/inbound` SHALL enqueue each admitted signal as one `ingest-signal` task on the `in.signal` queue.

The ordering key SHALL be the source name and the signal's `initiationId`, with one exception. A chat signal carrying the `conversationId` field is a reply, and its key SHALL be the root of the conversation that field addresses, found by a cheap read at accept.

- Two signals of one source sharing an `initiationId` SHALL run one after the other, in the order they were accepted.
- Two replies for one conversation SHALL run one after the other, whatever source posted them.
- Signals with different keys MAY run in parallel.
- A batch of N admitted signals SHALL yield N tasks, even when several share an `initiationId`.

The request carries the signal to the task unchanged, `reader` included. The task SHALL NOT depend on the request that created it.

#### Scenario: One task per admitted signal
- **WHEN** an adapter posts a batch of three signals, two of them with the same `initiationId`
- **THEN** three `ingest-signal` tasks are recorded on `in.signal`, and the two sharing a key run in acceptance order

#### Scenario: Different sources never share a key
- **WHEN** two sources each post a signal with the same `initiationId` and the signals match no conversation
- **THEN** the two tasks carry different ordering keys and may run in parallel

#### Scenario: Replies from two surfaces share their conversation's key
- **WHEN** a person replies on Telegram and another on the console to one conversation
- **THEN** both tasks carry the conversation root's key and run in acceptance order
