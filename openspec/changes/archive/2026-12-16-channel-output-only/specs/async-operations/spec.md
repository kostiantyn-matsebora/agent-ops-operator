## MODIFIED Requirements

### Requirement: Every asynchronous request is accepted, then processed
A request for an asynchronous command SHALL run an ACCEPT step in the request
and a PROCESS step on a manager consumer. The consumer MAY be on any replica.

The accept step SHALL be synchronous and cheap. It SHALL do, in order:

1. authenticate the caller and check its scope: an adapter's or state reader's scope, or the command credential on `/command/*`
2. check the shape of the body, and for a command, its `actor`
3. refuse an unknown channel or source
4. for a coordinator verb, stamp the move
5. mint an invocation id and durably enqueue the tasks
6. reply `202` with the invocation id and the task ids, except that a coordinator verb keeps the `200` and body it returns today and gains the same two fields

Everything else SHALL be the process step. The accept step SHALL NOT perform
the command's effect.

#### Scenario: The reply carries the invocation and its tasks
- **WHEN** a console asks to close one conversation
- **THEN** the reply is `202` and its body names the invocation and the task, as in the example below

```json
{
  "invocationId": "inv-4c2a",
  "taskIds": ["tsk-91e0"]
}
```

#### Scenario: A refusal at accept enqueues nothing
- **WHEN** a request fails authentication, body shape, names an unknown channel, or a command carries no actor
- **THEN** it is refused with its reason and no task is recorded

#### Scenario: The effect happens in the process step
- **WHEN** a close is accepted
- **THEN** the conversation has not necessarily reached `Closed` when the reply is sent, and the task shows when it has

### Requirement: Each command has one queue and one ordering key
Every asynchronous command SHALL map to one queue and one ordering key:

| Command | Queue | Ordering key |
|---|---|---|
| `close` | `conv` | the root conversation of the target |
| `exit` | `conv` | the root conversation of the target |
| `reopen` | `conv` | the root conversation of the target |
| `delete` | `conv` | the root conversation of the target |
| `reset-context` | `conv` | the root conversation of the target |
| `escalate` | `conv` | the root conversation of the target |
| `ensure-topic`, `send`, `close-topic`, `delete-conversation` | `out.<channel>` | the conversation |
| `ingest-signal`, a reply | `in.signal` | the root of the conversation the reply addresses |
| `ingest-signal`, any other signal | `in.signal` | the source and the signal's `initiationId` |

What the commands cover:

- `ingest-signal` covers an admitted inbound signal. A person's reply is one, a console send included. `POST /signal/inbound`'s accept step enqueues one per admitted signal, after authentication, body shape, the unknown-source refusal, the "signal received" receipt and the source's `attributeFilters`, never before them. The process step answers an in-place chat command, performs a typed `/close` or `/exit`, appends a reply, or creates the signal's `Signal`, per `async-signal-ingest`.
- A reply is a chat signal carrying the `conversationId` field. The accept step SHALL resolve the addressed conversation by a cheap read and key the task on its root, so a typed `/close` and the replies around it run in submission order.
- The typed commands `/close` and `/exit` arrive as a reply signal, and the processor turns them into the tasks above.
- `send` covers an input card, a run reply, a notice, a farewell, a reopen notice and an escalation message.

#### Scenario: Two closes under one root are serialized
- **WHEN** a close for a member and a delete for its root are accepted together
- **THEN** both tasks carry the root's key and run one after the other in submission order

#### Scenario: Two unrelated conversations run in parallel
- **WHEN** closes for conversations of two different roots are accepted together
- **THEN** their tasks may run at the same time

#### Scenario: A signal's key is its source and initiationId
- **WHEN** two signals from different sources are accepted sharing one `initiationId` and matching no conversation
- **THEN** their `ingest-signal` tasks carry different keys and may run in parallel

#### Scenario: A typed close and a reply are ordered
- **WHEN** a reply and a typed `/close` for one conversation are accepted in that order, from two different sources
- **THEN** both tasks carry the root's key and run in that order, so the reply is appended before the close
