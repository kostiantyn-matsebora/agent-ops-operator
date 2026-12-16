# conversation-read-state Specification

## Purpose
How far a conversation thread has been read: the per-channel watermark on
`Conversation.status.threads[]`, the per-identity overlay beside it, the
read command of `conversation-commands` that the manager serves for both, and
the backfill rules that keep an upgrade and a new reader from inventing a
backlog.

## Requirements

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

### Requirement: A reader with no watermark falls back to the channel's
A reader with no entry on a binding SHALL be treated as having the binding's
channel-wide `readAt`. This SHALL apply equally to a reader who has never
reported and to one whose entry was evicted.

Eviction SHALL therefore never present a reader with a backlog they cannot act
on — the same rule, for the same reason, as a binding that predates read
tracking being treated as read.

#### Scenario: A new reader inherits the channel's position
- **WHEN** a reader who has never reported a read views a conversation whose channel-wide watermark covers its latest activity
- **THEN** it is read for them, and no backlog is presented

#### Scenario: An evicted reader is not shown a backlog
- **WHEN** a reader's entry has been evicted and they view the conversation list
- **THEN** unreadness is answered from the channel-wide mark rather than from an absent watermark

### Requirement: The watermark only moves forward and never past the present
A reported watermark at or before the value already stored SHALL be treated as a
no-op: it SHALL NOT be written, SHALL NOT be an error, and SHALL be reported as
skipped.

Where a reader is named, "already stored" SHALL mean that READER's watermark, so
one reader's report SHALL NOT be skipped because another reader is further
ahead.

A reported watermark ahead of the manager's own clock SHALL be clamped to the
manager's current time.

A report MAY instead ask for a REWIND:

- it SHALL name a `reader` and a `readAt` time, with `rewind: true`
- it SHALL set that reader's own entry to the time, even where it is earlier than the stored one
- it SHALL never move the channel-wide mark
- naming no reader, it SHALL be refused with a 400 whose reason reads `rewind requires a reader`
- the clamp SHALL still apply

#### Scenario: A stale client cannot un-read a thread
- **WHEN** one client reports a thread read up to T2 and a second client with a stale view then reports the same thread read up to an earlier T1
- **THEN** the stored watermark remains T2 and the second report is skipped

#### Scenario: A skewed clock cannot mark the future read
- **WHEN** a client reports a watermark hours ahead of the manager's clock
- **THEN** the stored watermark is the manager's current time, and activity arriving after it is still unread

#### Scenario: Re-reporting an unchanged watermark writes nothing
- **WHEN** a thread whose watermark already covers its latest activity is reported read again
- **THEN** no status patch is issued and the report is skipped

#### Scenario: A reader rewinds their own mark
- **WHEN** a reader whose entry is at T2 asks for a rewind to T1
- **THEN** that reader's entry is T1, the channel-wide mark is unchanged, and every other reader's entry is unchanged

#### Scenario: A rewind with no reader is refused
- **WHEN** a rewind names no reader
- **THEN** it is refused with a 400 whose reason reads `rewind requires a reader`, and nothing is written

### Requirement: A thread is unread when its activity is newer than its watermark
A bound thread SHALL be considered unread when the conversation's
`status.lastActivity` is after that binding's `readAt`, or when the binding
carries `readTracked` with no `readAt` at all.

A channel with no binding on a conversation SHALL NOT be considered to have an
unread conversation there: with no thread there is no watermark and no claim to
make.

#### Scenario: New activity makes a read thread unread again
- **WHEN** a thread is reported read and the agent then posts a further answer
- **THEN** the thread is unread again

#### Scenario: A bound but never-read thread is unread
- **WHEN** a thread binding is created and nothing has reported it read
- **THEN** it is unread

#### Scenario: An unbound channel has nothing unread
- **WHEN** a conversation has no binding on a given channel
- **THEN** that conversation is not unread for that channel

### Requirement: Bindings that predate read tracking are treated as read
A thread binding without `readTracked` SHALL be treated as READ. The manager
SHALL set `readTracked` on every thread binding it creates from that point on,
for every channel.

A binding predating the mechanism cannot be distinguished from one nobody has
read, so it is backfilled quiet — the same rule, for the same reason, as
`status.runs[].deliveryTracked`. Without it, an upgrade presents every
conversation in the namespace as new.

#### Scenario: Upgrading does not invent a backlog
- **WHEN** the manager is upgraded in a namespace holding conversations whose threads were bound before this mechanism existed
- **THEN** those threads are reported as read and no unread backlog appears

#### Scenario: A thread bound after the upgrade starts unread
- **WHEN** a new conversation's thread binding is created after the upgrade
- **THEN** the binding carries `readTracked` and is unread until it is reported read

### Requirement: Read watermarks are opaque RFC3339Nano strings
`status.threads[].readAt` and `status.threads[].readers[].readAt` SHALL be strings in RFC3339Nano form, under the same JSON field names.

The type changed from a timestamp because the Kubernetes API serializes timestamps at second granularity. A rewind watermark then lost its sub-second part, and a message after it counted as unread forever.

NO MIGRATION IS NEEDED. Both the old and new CRD schema declare `readAt`
as `type: string` at the wire level — the old one added `format:
date-time`, a hint dropped rather than enforced.

A value an older manager stored is already exactly the RFC3339 string
this one expects, parsed by the same `ParseWatermark`, which accepts a
string with or without a fractional component. A pre-upgrade watermark
simply stays at second granularity until the next report advances it.

#### Scenario: A watermark keeps sub-second precision
- **WHEN** a reader reports or rewinds to a time with a sub-second component
- **THEN** the stored value round-trips through the API server with that component intact

#### Scenario: A stored second-granularity watermark survives the upgrade
- **WHEN** a Conversation written before this change holds `readAt: "2026-08-13T11:04:00Z"`
- **THEN** it parses as the same instant, and the next report or rewind compares against it as usual
