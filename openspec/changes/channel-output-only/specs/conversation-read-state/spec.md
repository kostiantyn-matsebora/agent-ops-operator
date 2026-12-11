## MODIFIED Requirements

### Requirement: A conversation thread carries how far it has been read
`Conversation.status.threads[]` SHALL carry a read watermark per binding:
`readAt`, the point in the conversation's activity up to which that channel's
thread has been seen, and `readTracked`, marking a binding created after read
reporting existed.

Read state SHALL be per THREAD and therefore per CHANNEL. A conversation bound to
several channels SHALL carry an independent watermark for each, and reading it on
one channel SHALL NOT mark it read on another.

The watermark SHALL be written only by the manager, on a mark-read or mark-unread command (`conversation-commands`). No adapter and no console
SHALL write it to the Kubernetes API directly, and no channel route SHALL write it.

A read mark names a conversation and a channel, never a thread id. The manager resolves the channel's binding on that conversation.

#### Scenario: Each bound channel reads independently
- **WHEN** a conversation is bound to two channels and one of them is marked read
- **THEN** only that channel's binding carries the watermark, and the other binding is unchanged

#### Scenario: The manager owns the write
- **WHEN** a read mark is commanded
- **THEN** the manager patches `Conversation` status and the calling component issues no Kubernetes write

#### Scenario: A channel route writes no mark
- **WHEN** an adapter holding only a channel token looks for a way to record a read
- **THEN** no `/channel/*` route offers one

### Requirement: A thread records a per-identity watermark where the transport has one
A thread binding SHALL additionally carry `readers[]`, a bounded list of
`{key, readAt}`, recording how far an individual reader has seen that thread.

`readAt` on the binding SHALL remain the CHANNEL-WIDE mark, for surfaces that
cannot tell one reader from another. The per-identity list is an OVERLAY: a
caller that names no reader keeps writing only the channel-wide mark, and
SHALL remain fully conformant.

`key` SHALL be OPAQUE to the manager. The manager SHALL NOT interpret it,
SHALL NOT derive it, and SHALL NOT store any identity from which it was derived.

The list SHALL be bounded at 50 entries per binding, evicting the oldest
`readAt` first.

#### Scenario: Two readers on one thread read independently
- **WHEN** one reader's console thread is marked read and a second reader has not been
- **THEN** the conversation is read for the first and unread for the second

#### Scenario: A transport with no reader identity is unaffected
- **WHEN** a read mark names no reader
- **THEN** the channel-wide watermark advances, no reader entry is written, and the command succeeds

#### Scenario: The manager stores no identity
- **WHEN** a read mark names a reader
- **THEN** the stored key is the opaque value supplied by the caller, and no address or other identity appears anywhere on the object

#### Scenario: The reader list stays bounded
- **WHEN** a fifty-first reader is marked on one binding
- **THEN** the entry with the oldest watermark is evicted and the new one is recorded
