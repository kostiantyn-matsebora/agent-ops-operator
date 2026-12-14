# channel-adapter-contract

## Purpose

The HTTP contract between the manager and out-of-process channel adapters: outbound op delivery, async completion, inbound routing, config/state/status serving, and auth.

## Requirements

### Requirement: Every outbound operation carries the conversation's correlation id

Each operation delivered on `/channel/ops` SHALL additionally carry the conversation's `correlationId`, beside the channel and conversation names it already carries. The id is OPAQUE to the adapter — carried, compared, never parsed.

This makes the adapter's thread mapping pure transport translation: `correlationId` on one side, the transport's thread id on the other. No adapter needs the retired signature-hash label, a `status.threads` lookup of its own, or a member-origin backref.

The operation's `conversationId` field changes meaning. It carried the signal's correlation key, and now carries the conversation's system identity. The correlation key moves to `correlationId`.

That is a BREAKING change for an adapter that read it. The wire `contract` value moves from `2` to `3`, and the specification document moves MAJOR.

An adapter declaring `2` SHALL be refused with the existing `400` naming the version to build against. It is never served an operation whose `conversationId` silently means something else.

#### Scenario: An op arrives with the id

- **WHEN** an adapter receives any operation for a conversation that carries a `correlationId`
- **THEN** the operation names that id verbatim, beside the conversation and channel names

#### Scenario: An adapter that ignores the id stays conformant

- **WHEN** an adapter declaring `contract` `3` never reads the field
- **THEN** it receives and completes operations unchanged, as any conformant adapter does

#### Scenario: An outdated adapter is refused, not served

- **WHEN** an adapter declaring the retired wire `contract` value polls for operations
- **THEN** the manager refuses it with the `400` that names the version to build against

#### Scenario: A legacy conversation delivers without one

- **WHEN** an operation is delivered for a conversation created before `correlationId` existed
- **THEN** the field is absent and the operation is otherwise complete

### Requirement: A channel adapter never mints a correlation id

A channel adapter SHALL NOT create, derive or alter any correlation id. It sits downstream of signal processing: the manager-issued `correlationId` reaches it with the binding and its operations.

The adapter's only id work is transport translation — `correlationId` on one side, the thread id on the other.

An inbound message on a bound thread stays reply-only (`POST /channel/inbound`, the existing invariant that a channel CARRIES a conversation and never starts one). It is correlated by the binding's `correlationId` — the adapter attaches what it was given and mints nothing.

Origination from a chat surface stays on the signal lane, owned by `chat-signal-origination`, never on this contract.

#### Scenario: A reply carries the id it was given

- **WHEN** a person replies in a bound thread and the adapter posts it inbound
- **THEN** the message is correlated by the `correlationId` the manager issued for that binding, and the adapter has created no id of its own

#### Scenario: No origination through the channel contract

- **WHEN** a channel adapter wants a new conversation started
- **THEN** no `/channel/*` route accepts one — origination travels the signal lane, where the originating surface supplies the `initiationId`

### Requirement: Every outbound operation carries the conversation's identity

Each operation delivered on `/channel/ops` SHALL additionally carry `conversationId`, the conversation's system identity (`conversation-identity`), beside the display name in `conversation` and the `correlationId`. The value is OPAQUE to the adapter — carried, compared for equality, never parsed, and never shown to a person as a name.

`conversationId` is the field an adapter keys its own per-conversation state on. `conversation` stays what a person reads. A name can be reused by a later conversation and `conversationId` never is, so state keyed on the name can be inherited by a stranger.

An adapter points back at a conversation by `threadId` on `POST /channel/inbound` and `POST /channel/read`, never by name or by `conversationId`. Those requests are unchanged.

The field travels with the `contract` `3` bump of the requirement above. An adapter that does not use it SHALL remain fully conformant, ignoring it as it ignores any field it does not know.

The three names are distinct and SHALL NOT be conflated:

| Field | Is |
|---|---|
| `conversation` | the display name, reusable, what a person types |
| `conversationId` | the system identity, unique for one life of a conversation |
| `correlationId` | the signal's adopted `initiationId`, shared by many conversations, empty for a chat-originated one |

#### Scenario: An op carries all three

- **WHEN** an adapter receives an operation for a signal-originated conversation named `alert-node-down-ns-2`
- **THEN** the operation carries `conversation` as `alert-node-down-ns-2`, `conversationId` as the identity minted for that life of the name, and `correlationId` as the adopted `initiationId`

#### Scenario: A reused name is told apart

- **WHEN** a conversation is deleted, a new one is created under the same name, and an adapter still holds state keyed on the first one's `conversationId`
- **THEN** operations for the new conversation carry a different `conversationId`, and the adapter's state for the first is not applied to it

#### Scenario: An adapter at the current contract may ignore the field

- **WHEN** an adapter declaring `contract` `3` never reads `conversationId`
- **THEN** it receives and completes operations as any conformant adapter does

### Requirement: Asynchronous operation completion
The manager SHALL expose `POST /channel/ops/{id}/done` accepting the report of an acknowledged operation. For `ensure-topic` it is the thread id string to store in the conversation's status. For `close-topic` it is an empty body on success. For failures it is an error the manager records. A failure SHALL be final: the manager SHALL NOT redeliver the operation, and what is still owed is re-derived from conversation state only after the kind's cool-off.

| Kind | Cool-off |
|---|---|
| stable (replies, inputs, notices) | 5 minutes |
| ephemeral (acks) | 1 minute |
| topic (`ensure-topic`, `close-topic`) | 5 minutes |
| `delete-conversation` | none, never re-derived |

The Conversation reconciler SHALL tolerate the pending window between enqueue and report: inputs stay queued, serial-per-conversation semantics hold, and runtime-pod handling proceeds per existing ordering rules.

A failed `close-topic` or `delete-conversation` is the exception to the failure rule above: it SHALL be logged and SHALL write no Conversation condition. A failed `close-topic` SHALL NOT be exempt from re-derivation.

The conversation survives its close. The thread stays absent from `status.threadsArchived[]`, so the archive is still owed and a later reconciliation re-derives the op.

A failed `delete-conversation` is logged and not re-derived. No object remains to carry the obligation.

#### Scenario: Topic id lands asynchronously
- **WHEN** an adapter reports an `ensure-topic` op done with `{threadId: "9876"}`
- **THEN** that channel's binding in the conversation's `status.threads[]` carries `"9876"` and dispatch proceeds normally

#### Scenario: Failed op is surfaced, not silently dropped
- **WHEN** an adapter reports an op failed with an error
- **THEN** the failure is observable on the Conversation (condition or event), is final, and the operation is eligible for re-derivation after the cool-off

#### Scenario: Close-topic completes with an empty result
- **WHEN** an adapter archives the thread and reports the `close-topic` op done with an empty body
- **THEN** the thread is recorded in `status.threadsArchived[]`

#### Scenario: Failed close-topic is re-derived
- **WHEN** an adapter reports a `close-topic` op failed
- **THEN** the thread stays absent from `status.threadsArchived[]` and a later reconciliation, after the cool-off, enqueues the op again

#### Scenario: Failed close-topic is logged without a condition
- **WHEN** an adapter reports a `close-topic` op failed
- **THEN** the failure is logged, no Conversation condition is written, and a later reconciliation re-derives the op while the object exists

#### Scenario: Failed delete-conversation is not re-derived
- **WHEN** an adapter reports a `delete-conversation` op failed
- **THEN** the failure is logged and no op is re-derived

### Requirement: Inbound messages enter through the shared router
The manager SHALL expose `POST /channel/inbound` accepting `{channel, threadId, text, sender?}` as the CONTINUATION path only: `threadId` is REQUIRED, and the message SHALL be routed through the transport-neutral router as a reply input on the matching conversation (busy-ack preserved). Resulting acks SHALL flow back to the adapter as `send` operations, and the message SHALL be delivered to every OTHER bound channel that did not already display it as a `relay` message carrying its attribution as fields rather than composed into the text. Whether the originating surface displayed it is the serving adapter's declaration (`ChannelAdapter.spec.echoesOwnMessages`), not a property of the message — the decision is made PER DESTINATION. In-process (registry) providers SHALL use the same operation pipeline so routing behavior is identical for built-in and external types.

The ORIGINATION branch is removed: command parsing and default-profile conversation creation no longer occur here, and a message in an unrecognized thread is no longer adopted as a new conversation. A request without `threadId` SHALL be rejected with a message naming the signal path as the origination route. Channel implementations MAY omit inbound entirely when a separate component handles their ingest.

#### Scenario: Threaded reply is queued serially
- **WHEN** an adapter posts an inbound message whose thread id matches a conversation with an inflight unit
- **THEN** a reply input is appended (not dispatched concurrently) and a busy-ack `send` op is emitted

#### Scenario: Missing thread id is refused, not originated
- **WHEN** an adapter posts an inbound message with no thread id
- **THEN** the request is rejected with a message naming the signal path, and no Conversation is created

#### Scenario: Unknown thread is not adopted
- **WHEN** an adapter posts an inbound message whose thread id matches no conversation
- **THEN** no conversation is created or adopted

#### Scenario: Reply still reaches every channel that has not shown it
- **WHEN** a reply arrives on one channel of a multi-channel conversation
- **THEN** it is delivered as a `relay` message to every other bound channel, attributed by each adapter's own rendering, and to the originating one too when its adapter declares that it does not echo a person's own message

### Requirement: Adapters need no Kubernetes access
The contract SHALL carry everything an adapter needs beyond ops and inbound: `GET /channel/channels?adapter=<t>` returns the channels of that type with their opaque `spec.config` **and a `credentialEnvPrefix` locating each channel's projected credentials in the adapter's own environment (Secret key `K` is env `<prefix>K`)**; `GET/PUT /channel/state/{channel}/{key}` persists adapter cursor state (manager-side, as Channel annotations) across adapter restarts; `POST /channel/channels/{name}/status` sets the Channel's Ready condition (adapters report their own config validation results there). The prefix SHALL be derived from projection metadata (the Channel name), never from Secret values or key enumeration.

#### Scenario: Adapter reads its config through the contract
- **WHEN** an adapter lists `GET /channel/channels?adapter=telegram`
- **THEN** it receives each `adapter: telegram` Channel's name and raw `spec.config` without any Kubernetes API access

#### Scenario: Adapter locates per-channel credentials
- **WHEN** a served Channel has `credentialsSecretRef` projected under prefix `AGENTOPS_CRED_HOME_OPS_`
- **THEN** the channel listing entry carries `credentialEnvPrefix: "AGENTOPS_CRED_HOME_OPS_"` and the adapter resolves Secret key `botToken` as env `AGENTOPS_CRED_HOME_OPS_botToken`

#### Scenario: Cursor state survives adapter restart
- **WHEN** an adapter PUTs state key `offset` and later restarts and GETs it
- **THEN** the previously written value is returned

#### Scenario: Invalid config surfaces on the Channel
- **WHEN** an adapter reports `ready: false` with a reason for a misconfigured Channel
- **THEN** the Channel's status carries a False Ready condition with that reason

### Requirement: Adapter endpoints are authenticated without manager secret reads
All `/channel/*` endpoints SHALL require a bearer token that the manager receives via its own deployment environment (no Secret API reads by the manager — the manager SHALL perform zero secret reads after this change). Requests with a missing or invalid token SHALL receive 401. Comparison SHALL be constant-time. In addition to the master token (full scope, hand-deployed adapters), the manager SHALL accept per-adapter tokens derived as `HMAC(masterKey, adapter name)` — validated by re-derivation (stateless, no storage) and **scoped to the routing key the adapter serves, which is its name**: a per-adapter token presented for another key's ops, state, or status SHALL receive 403.

#### Scenario: Valid adapter token
- **WHEN** an adapter calls any `/channel/*` endpoint with the shared bearer token
- **THEN** the request is served

#### Scenario: Missing or wrong token
- **WHEN** a `/channel/*` request lacks the token or presents a wrong one
- **THEN** the manager responds 401 without processing the operation or message

#### Scenario: Token validation survives manager restart
- **WHEN** the manager restarts and an adapter re-polls with its previously issued derived token
- **THEN** the token validates by re-derivation with no Secret reads or stored state

#### Scenario: Per-adapter token is scoped to its name
- **WHEN** the `slack` adapter's derived token is used to poll `/channel/ops?adapter=telegram`
- **THEN** the manager responds 403

### Requirement: ensure-topic may carry a previous thread id as a hint
The `ensure-topic` operation's topic descriptor MAY carry `previousThreadId`,
set only when a closed conversation is being reopened: the thread that
conversation used before its topics were archived.

It is a HINT, and IGNORING IT SHALL BE A VALID IMPLEMENTATION. An adapter whose
transport can un-archive SHOULD honour it and return that same thread id, so the
conversation continues where it left off with its history above the new
messages. An adapter whose transport has no such notion SHALL open a fresh
thread and return the new id. The manager SHALL record whatever comes back.

There SHALL be no `reopen-topic` operation kind. A new kind is a new thing every
adapter must implement, and most transports cannot un-archive — so most
implementations would be a second name for `ensure-topic`. The hint inverts the
cost: an adapter that does nothing with it is already correct.

Whether a transport can un-archive SHALL remain the ADAPTER's decision. The
manager holds no transport knowledge, by the same rule that keeps escaping,
message-length limits and thread naming out of it.

A consequence to accept: a reopened conversation may continue in its old thread
on one channel and a fresh thread on another. That is what those two transports
can actually do, and both are recorded.

#### Scenario: An adapter that can un-archive returns the same thread
- **WHEN** an adapter whose transport supports un-archiving receives `ensure-topic` with `previousThreadId`
- **THEN** it un-archives that thread and returns the same id

#### Scenario: An adapter that ignores the hint stays correct
- **WHEN** an adapter that cannot un-archive receives `ensure-topic` with `previousThreadId`
- **THEN** it creates a new thread, returns the new id, and the operation succeeds

#### Scenario: A fresh conversation carries no hint
- **WHEN** `ensure-topic` is delivered for a conversation that was never closed
- **THEN** `previousThreadId` is absent and the adapter creates a thread as it always has

### Requirement: Manager verbs let a bound surface act on a conversation it carries
The manager SHALL expose three operations a channel adapter may call over its
existing authenticated contract, each naming a conversation and the channel the
caller serves:

| Verb | Does |
|---|---|
| reopen | returns a `Closed` conversation to `Idle` |
| delete | removes a conversation that is ALREADY `Closed` |
| reset-context | clears the conversation's runtime context handle |

Reach SHALL be the BINDING — a surface may act on a conversation whose
`spec.channelRefs` names its channel — read from the CONVERSATION and never
taken from the request. Delete SHALL additionally refuse any conversation that
is not already `Closed`, with a reason naming the missing step.

Reset-context SHALL clear the handle under both its current and its retired
spelling, so the dual-read that exists for upgrades cannot resurrect what the
call removed, SHALL record a `ContextContinuity=False` condition naming the
operator as the cause, and SHALL announce itself on every bound thread — a
conversation that silently resumed without its memory is what the verb exists to
prevent. A conversation carrying no handle SHALL be reported as success, because
the caller wanted a conversation with no stale handle and that is what they have.

These are not a remote CLOSE verb. Closing remains reachable only by posting
`/close` on a thread the surface holds. They exist because a closed conversation
holds no thread, so the proof of membership that closing relies on is
unavailable, and the binding that put the thread there is the next-strongest.

#### Scenario: A bound surface may use all three verbs
- **WHEN** an adapter calls any of the three for a conversation whose bindings name its channel
- **THEN** the manager performs it

#### Scenario: An unbound surface is refused with a reason
- **WHEN** an adapter calls any of the three for a conversation its channel is not bound to
- **THEN** the request is refused and the reason names the binding that would extend its reach

#### Scenario: A reset conversation is told it starts fresh
- **WHEN** an adapter resets the context of a conversation that carries a handle
- **THEN** the handle is cleared under both spellings, the conversation carries `ContextContinuity=False` naming the operator, and every bound thread is told

#### Scenario: Resetting a conversation with no handle succeeds
- **WHEN** an adapter resets the context of a conversation that carries none
- **THEN** the call succeeds reporting that nothing was cleared, rather than failing

#### Scenario: Delete refuses anything not already closed
- **WHEN** an adapter asks to delete a conversation that is not `Closed`
- **THEN** the request is refused and the conversation is not closed as a side effect

### Requirement: A delete-conversation operation reports that a conversation ended for good
The manager SHALL deliver an operation of kind `delete-conversation` once per
bound thread when a `Conversation` is being deleted. It SHALL carry the target
thread id and a typed message in the ordinary markdown subset, stating that the
conversation and its record are gone and that a new message starts a new
conversation.

The operation reports a FACT about the conversation; what it means for a thread
SHALL be the adapter's decision. An adapter MAY post the message, archive the
thread, delete it, rename it, or express the ending in whatever way its
transport affords. It SHALL NOT silently do nothing: an adapter that cannot act
SHALL complete the operation with an error.

It is named for the CONVERSATION rather than the topic because the conversation
is what ended. `ensure-topic` and `close-topic` instruct an adapter about a
thread; this one informs it about a lifecycle event whose thread consequence the
adapter chooses.

`delete-conversation` SHALL REPLACE `close-topic` on the deletion path. A
conversation being deleted SHALL receive one or the other, never both, so an
adapter never has to decide whether a pair means one ending or two.

An adapter that has not implemented the kind SHALL remain correct: unknown kinds
are already tolerated, the operation is reported failed, and deletion proceeds
once the grace expires.

#### Scenario: A deleted conversation's threads are told
- **WHEN** a `Conversation` bound to two channels is deleted
- **THEN** each serving adapter receives one `delete-conversation` operation carrying that channel's thread id and the notice

#### Scenario: Closing and deleting are distinguishable
- **WHEN** an adapter receives `close-topic` and later `delete-conversation` for the same thread
- **THEN** the first means the thread is archived and the conversation may return, and the second means it will not

#### Scenario: A conversation deleted without being closed gets one operation
- **WHEN** a conversation that was never closed is deleted
- **THEN** its threads receive `delete-conversation` and no `close-topic`

#### Scenario: An adapter that does not implement the kind still deletes cleanly
- **WHEN** an adapter completes `delete-conversation` with an unknown-kind error
- **THEN** the deletion proceeds after the bounded grace and the object is removed

### Requirement: An adapter MAY report a thread read
The channel adapter contract SHALL offer `POST /channel/read`, by which an
adapter reports how far one or more of its threads have been seen. The request
SHALL name the channel and carry a list of `{threadId, readAt}` entries; the
manager SHALL resolve each thread to its conversation and write the watermark to
that conversation's status.

Each entry MAY additionally carry a `reader` — an OPAQUE key identifying who
read it, computed by the adapter. When present the manager SHALL record that
reader's own watermark; when absent it SHALL advance the channel-wide one. The
manager SHALL NOT derive, interpret or reverse the key, and an adapter SHALL NOT
send an address or any other identity in it.

The verb SHALL be OPTIONAL, and so SHALL the `reader` field within it. An adapter
that never calls it SHALL remain fully conformant, and its threads SHALL simply
carry no watermark; one that calls it without a reader SHALL remain fully
conformant, and its threads SHALL carry only the channel-wide mark.

#### Scenario: An adapter reports a read for one reader
- **WHEN** an adapter posts a read naming an opaque reader key
- **THEN** that reader's watermark advances and no other reader's does

#### Scenario: A reader-less report still works
- **WHEN** an adapter posts a read with no reader
- **THEN** the channel-wide watermark advances, exactly as before the field existed

The route SHALL be guarded by the same adapter authentication and channel scope
as every other `/channel/*` route: an adapter SHALL be able to report reads only
for channels it serves.

#### Scenario: An adapter reports a thread read
- **WHEN** an adapter posts a read for a thread on a channel it serves
- **THEN** the manager writes the watermark to that thread's binding and answers with the per-thread outcome

#### Scenario: An adapter cannot report for another adapter's channel
- **WHEN** an adapter scoped to one adapter name posts a read for a channel served by another
- **THEN** the request is refused with 403 and nothing is written

#### Scenario: An unauthenticated report is refused
- **WHEN** a read report arrives without a valid adapter token
- **THEN** it is refused with 401

#### Scenario: An adapter that never reports stays conformant
- **WHEN** an adapter implements every other contract operation and never calls this one
- **THEN** it serves its channels normally and its threads carry no watermark

### Requirement: A read report is a bounded batch with per-thread outcomes
A read report SHALL carry at most 50 entries, bounded by the manager and not only
by the caller. The response SHALL carry one outcome per requested thread —
`marked`, `skipped` or `failed` — with a reason for anything not marked, plus
totals. A batch in which some threads were not marked SHALL still be a successful
request, and a failure on one entry SHALL NOT stop the rest.

#### Scenario: An oversized batch is refused
- **WHEN** a read report carries more than 50 entries
- **THEN** the request is rejected with 400 and nothing is written

#### Scenario: A mixed batch succeeds with per-thread detail
- **WHEN** a batch marks some threads, skips others whose watermark would not advance, and fails on one whose conversation has been deleted
- **THEN** the response is 200 and names each thread with its own outcome and reason, plus the totals

#### Scenario: An unknown thread does not fail the batch
- **WHEN** a batch names a thread no conversation holds
- **THEN** that entry is reported failed with a reason and the remaining entries are still marked

### Requirement: Outbound pacing belongs to the adapter
An adapter SHALL pace its own outbound calls to its transport's documented
limits. The manager SHALL NOT model per-transport rate limits, expose a pacing
setting, or delay operation hand-out on a transport's behalf — a transport's
budget is transport knowledge, on the same footing as message length caps,
escaping, and thread naming, all of which the contract already places in the
adapter.

Pacing SHALL be applied to every call an operation makes, including thread
creation, so that a burst of new conversations is spread rather than rejected.

#### Scenario: Burst is spread rather than rejected
- **WHEN** the manager hands the adapter more operations in a short interval than the transport's budget allows
- **THEN** the adapter spreads the calls within budget and every operation completes, rather than a subset being rejected

#### Scenario: Manager declares no pacing
- **WHEN** an adapter for a transport with different limits is added
- **THEN** no manager-side change is required, because the manager holds no rate-limit knowledge for any transport

### Requirement: The contract serves the command vocabulary
The contract SHALL expose the manager-published command vocabulary to an
authenticated adapter, so an adapter with no Kubernetes access can tell a person
what may be typed.

The response SHALL carry the vocabulary entries and the revision identifying
them. Access SHALL require nothing beyond the adapter authentication the
contract already defines.

#### Scenario: An adapter reads the vocabulary
- **WHEN** an authenticated adapter requests the vocabulary
- **THEN** it receives the entries and the current revision

#### Scenario: Authentication is unchanged
- **WHEN** an unauthenticated request is made for the vocabulary
- **THEN** it is refused exactly as every other contract endpoint refuses one

### Requirement: The outbound long-poll carries the vocabulary revision
Every response to the outbound operation long-poll SHALL carry the current
vocabulary revision — a delivered operation and an empty result alike. An
adapter observing a revision different from the one it last fetched SHALL
refetch the vocabulary.

The revision SHALL be additive and OPTIONAL to act on. An adapter that ignores
it SHALL remain fully conformant, and the outbound message contract version
SHALL NOT change: nothing an existing adapter reads is altered, moved or
removed.

This carries a change to an adapter that is otherwise idle, without a second
connection and without the manager needing to reach the adapter — adapters are
not required to be addressable, and the contract stays pull-only.

#### Scenario: An empty poll still carries the revision
- **WHEN** the long-poll times out with no operation to deliver
- **THEN** the empty result carries the current revision

#### Scenario: A delivered operation carries it too
- **WHEN** an operation is delivered
- **THEN** the same response carries the current revision

#### Scenario: An older adapter is unaffected
- **WHEN** an adapter built before the vocabulary existed long-polls
- **THEN** it receives operations unchanged, declares the same contract version,
  and is not refused

#### Scenario: The manager never dials the adapter
- **WHEN** the vocabulary changes
- **THEN** the manager opens no connection to any adapter, and the change is
  observed on the next long-poll response

### Requirement: Delivery operation ids are published shapes

The manager SHALL mint stable, published ids for the two deliveries
of conversation content:

| Delivery | Id shape |
|---|---|
| an agent's reply, per run | `send:<conversation>:<channel>:<runId>` |
| a person's input, fanned out | `input:<conversation>:<input>:<channel>` |

Each SHALL be stable across redelivery and manager restarts, because the id is
what makes at-least-once delivery deduplicable.

A consumer MAY parse a published shape. In each, the conversation and channel
segments are Kubernetes names, which cannot contain the separator — so the one
remaining segment is recovered by position, whatever it contains.

Any id matching NO published shape SHALL stay opaque. An adapter SHALL NOT
infer structure the contract does not publish, so an unpublished id can change
without breaking anyone.

#### Scenario: An input delivery carries the published id

- **WHEN** one input is fanned out to a bound channel and the operation is later redelivered
- **THEN** both deliveries carry `input:<conversation>:<input>:<channel>`, the same id both times

#### Scenario: A consumer correlates by the published shape

- **WHEN** an adapter correlates a delivered `send` with the input or run it carries
- **THEN** the published shape yields the conversation, the channel and the remaining segment, anchored on the name segments that cannot contain a separator

#### Scenario: An unpublished id stays opaque

- **WHEN** an operation arrives whose id matches no published shape
- **THEN** the adapter treats the id as opaque, completes the operation by that id verbatim, and infers nothing from its content

### Requirement: An adapter reads, acknowledges, then reports each outbound operation
The manager SHALL expose `GET /channel/ops?adapter=<name>&contract=<version>&wait=<seconds>`. It SHALL offer the next outbound operation for any Channel served by that adapter and answer 204 on timeout. A read SHALL change nothing, and any manager replica SHALL answer it.

The adapter SHALL acknowledge an operation with `POST /channel/ops/{id}/ack?adapter=<name>` before acting on it. The reply SHALL be `{ok, deliveryTtlSeconds, consumed}`. It SHALL answer `404` when the operation is gone and `409` when it is held but not offered. The acknowledgement SHALL be idempotent.

From the acknowledgement the operation SHALL be the adapter's: the manager SHALL NOT send it again, and a delivery TTL SHALL start, declared per kind (stable 10 minutes, ephemeral 2 minutes, topic operations 5 minutes, `delete-conversation` 5 minutes). The adapter SHALL then report the operation done or failed with `POST /channel/ops/{id}/done`. An operation with no report when its TTL passes SHALL be failed by the manager, and a failure SHALL be final.

The parameter names the adapter, the same value Channels carry in `spec.adapter`, replacing the former `?type=`.

A request carrying the retired parameter SHALL fail with 400 naming the replacement, rather than being served an empty list. The polling adapter SHALL additionally declare the outbound contract version it speaks in `contract=<version>`. An absent or unsupported declaration SHALL fail with 400 naming what is expected.

```
GET  /channel/ops?adapter=slack&contract=2&wait=25
200  {"id":"send:conv-1:chat-ops:run-7","channel":"chat-ops","kind":"send","message":{...}}
POST /channel/ops/send:conv-1:chat-ops:run-7/ack?adapter=slack
200  {"ok":true,"deliveryTtlSeconds":600,"consumed":false}
POST /channel/ops/send:conv-1:chat-ops:run-7/done   {}
200  {"ok":true}
```

Every operation SHALL carry a stable id, the channel and conversation names, a kind, and a kind-specific **structured** payload, never pre-rendered display text:

| Kind | Payload |
|---|---|
| `send` | a typed message (`signal`, `answer`, `relay`, or `notice`) with markdown-valued free text and typed structured fields, plus the target thread id |
| `ensure-topic` | a topic descriptor (`conversation`, `pipeline?`, `source?`, `title`, `labels`, `kind`), never a rendered title string. `pipeline` is inferred and MAY be empty |
| `close-topic` | the target thread id, asking the adapter to archive or close that thread on its transport |
| `delete-conversation` | the target thread id and the notice, reporting that the conversation ended for good |

Escaping, length limits, chunking, truncation, and thread naming SHALL be the adapter's responsibility. The manager SHALL emit no transport markup and declare no maximum message size.

Operations SHALL be derived from CR state or router actions, such that an operation lost in flight is re-derived or safely skipped. Adapters MUST treat an id as opaque and tolerate an operation offered more than once before it is acknowledged.

#### Scenario: Adapter receives a topic-creation op
- **WHEN** a Conversation referencing a Channel with `adapter: slack` is reconciled with no `threadId` and an adapter is long-polling `/channel/ops?adapter=slack`
- **THEN** the adapter is offered an `ensure-topic` operation identifying that conversation, carrying a descriptor it names the thread from

#### Scenario: Adapter receives a topic-close op
- **WHEN** a Conversation bound to a Channel with `adapter: slack` is closed while holding a thread id
- **THEN** the adapter is offered a `close-topic` operation carrying that thread id

#### Scenario: No ops available
- **WHEN** an adapter long-polls and no operation becomes available within `wait`
- **THEN** the manager responds 204 and the adapter re-polls

#### Scenario: A read is not a hand-over
- **WHEN** an adapter reads an operation and stops before acknowledging it
- **THEN** the next read offers the same operation, since no delivery had begun

#### Scenario: Unacknowledged op survives a manager restart
- **WHEN** the manager restarts while an `ensure-topic` op is queued but not acknowledged
- **THEN** the operation is still offered, or reconciliation re-enqueues an equivalent one, and the conversation still gets its topic

#### Scenario: Retired parameter fails loudly
- **WHEN** an adapter built against the old contract polls `/channel/ops?type=slack`
- **THEN** the manager responds 400 naming `adapter` as the expected parameter

#### Scenario: Outdated outbound contract fails loudly
- **WHEN** an adapter that expects string-valued `send` ops polls for operations
- **THEN** the manager responds 400 naming the required contract version, rather than delivering messages it would post as empty text

#### Scenario: Send ops carry meaning, not markup
- **WHEN** a `send` op is delivered for an agent's answer
- **THEN** it carries an `answer` message with a markdown body and no transport markup, and the adapter renders it

#### Scenario: An adapter that never acknowledges is offered the op forever
- **WHEN** an adapter built against the previous contract reads an op and never acknowledges it
- **THEN** the manager offers the same op on every read and the adapter delivers nothing it can be held to, which is why adapters upgrade together with the manager

#### Scenario: A failed op is final
- **WHEN** an adapter reports an acknowledged op failed, or never reports it before its TTL
- **THEN** the manager does not redeliver it, and what is owed is re-derived after the kind's cool-off

### Requirement: Adapters absorb retryable backpressure inside the delivery TTL
An adapter SHALL distinguish **retryable** transport conditions, such as rate limits, timeouts, and transient server errors, from **terminal** ones. It SHALL retry retryable conditions in-process before reporting the operation.

Only a terminal failure, or exhaustion of the adapter's retry budget, SHALL be reported as an error to `POST /channel/ops/{id}/done`.

When the transport states how long to wait, the adapter SHALL honor that value rather than applying its own backoff. The adapter's total in-process retry budget for one operation SHALL remain strictly below the `deliveryTtlSeconds` the acknowledgement stated, leaving room to report.

The budget is PER OPERATION, never per transport call. An operation that makes several calls, such as a reopen plus a create, one send per chunk, or a fallback, SHALL charge every call's wait, retry and own timeout against the one budget.

An adapter that overruns the TTL is failed by the manager while it may still be delivering, and a failed operation is not offered again. Reporting a retryable condition as an operation failure gives up the delivery for a condition the adapter could have ridden out, and adapters SHALL NOT treat it as the normal path.

#### Scenario: Rate limit is slept out rather than reported
- **WHEN** the transport rejects a `send` with a retryable rate-limit error and a stated wait
- **THEN** the adapter waits the stated interval, retries the same operation, and reports success without the manager observing a failure

#### Scenario: Retry budget stays under the delivery TTL
- **WHEN** an operation's retries would exceed the acknowledged delivery TTL
- **THEN** the adapter abandons the retry and reports the operation failed while the TTL still holds, rather than the manager failing it at the TTL

#### Scenario: A multi-call operation shares one budget
- **WHEN** an operation requires several transport calls and each is rate-limited in turn
- **THEN** the summed waits and timeouts stay below the delivery TTL, or the adapter reports failure while it still holds

#### Scenario: Terminal error is reported immediately
- **WHEN** the transport rejects an operation for a reason retrying cannot fix, such as a missing thread or a rejected credential
- **THEN** the adapter reports the failure without retrying and the manager applies its own recovery rules for that operation kind

### Requirement: Receipt-only adapters acknowledge on receipt
The adapters named by the manager's `CHANNEL_RECEIPT_ADAPTERS` (the console by default) SHALL be the declared exception to the delivery TTL. Their acknowledgement SHALL be only their receipt of the operation from the manager, answered `consumed: true` with no delivery TTL. They SHALL NOT report, and the manager SHALL perform the delivery side effects and delete the operation at the acknowledgement.

A receipt adapter MAY read `GET /channel/ops/stream`, which pushes each unacknowledged operation once per connection and offers again, after a reconnect, exactly the operations never acknowledged. The stream SHALL have no cursor. An adapter outside the set SHALL be answered `404`.

The exception SHALL be configuration and never code: a new adapter SHALL need no manager change, and SHALL be receipt-only only by being named.

The manager SHALL assign a receipt adapter's thread id when it enqueues `ensure-topic`.

#### Scenario: A receipt adapter reports nothing
- **WHEN** the console acknowledges an op
- **THEN** the reply carries `consumed: true`, the manager deleted the op, and no `/done` call follows

#### Scenario: A reconnect is offered only what was never acknowledged
- **WHEN** the console's stream drops after acknowledging some ops and not others, and it reconnects
- **THEN** it is pushed exactly the ops it never acknowledged

#### Scenario: Another adapter has no stream
- **WHEN** an adapter outside the receipt set requests the stream
- **THEN** the manager answers `404`

### Requirement: A coordinator vocabulary entry carries the declared icon

A vocabulary entry of kind `coordinator` SHALL carry `entries[].icon` as the Coordinator declares it, as an entry of kind `pipeline` already does. The manager SHALL publish the string as declared and SHALL publish no icon when none is declared. It SHALL NOT publish a kind default.

An adapter SHALL draw what its transport can and omit the rest. An adapter MAY draw the kind default for an entry that declares none. It SHALL NOT be required to.

The vocabulary revision SHALL change when a Coordinator's icon changes.

```json
{ "kind": "coordinator", "name": "triage", "icon": "aops:search" }
```

#### Scenario: A declared Coordinator icon is published
- **WHEN** a Ready Coordinator declares `aops:search`
- **THEN** its vocabulary entry carries `"icon": "aops:search"`

#### Scenario: No icon declared publishes none
- **WHEN** a Ready Coordinator declares no icon
- **THEN** its entry carries no `icon` and no kind default

#### Scenario: A changed icon changes the revision
- **WHEN** a Coordinator's icon changes
- **THEN** the vocabulary revision differs from the one before

#### Scenario: An adapter owes no icon
- **WHEN** an adapter's transport cannot draw an entry's icon
- **THEN** the adapter omits it and remains conformant
