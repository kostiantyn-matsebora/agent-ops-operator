# conversation-commands Specification

## Purpose
The manager operations that act on a conversation: close, reopen, delete, reset context, mark read and mark unread. They are commands from an operator application, not channel traffic, so they have a surface and a credential of their own, and every call records who acted.

## Requirements

### Requirement: A dedicated credential opens the command surface

The manager SHALL serve the conversation commands under `/command/*` and nowhere else. Every request SHALL carry `Authorization: Bearer <token>`, compared in constant time against a command credential the manager receives through its own environment at process start.

The command credential SHALL be a fourth credential. It SHALL be distinct from the adapter credential, the control-plane credential and the state-read credential. The chart SHALL render it as its own Secret and the kubelet SHALL project it into the manager.

A caller that is a reconciler-owned workload SHALL receive a copy as a key of the Secret its channel already reads. The chart SHALL fail the render when the copies differ.

The manager SHALL read no Secret for it.

It SHALL open `/command/*` alone. A refusal SHALL name its reason.

#### Scenario: The command credential reaches the command surface

- **WHEN** a caller presents the command credential on `/command/*`
- **THEN** the handler runs

#### Scenario: A missing or wrong credential is refused

- **WHEN** a caller presents no credential, or one that does not match
- **THEN** the manager responds 401 naming the surface and the handler does not run

#### Scenario: No other credential opens the command surface

- **WHEN** a caller presents the master adapter token, a derived adapter token, the control-plane credential, the state-read credential or a coordinator token on `/command/*`
- **THEN** the manager responds 401 and no command runs

#### Scenario: The command credential opens nothing else

- **WHEN** a caller presents the command credential on `/channel/*`, `/signal/*`, `/state/*`, `/control-plane/*`, `/work` or `/coordinate/*`
- **THEN** the manager responds 401

#### Scenario: One credential is refused as two

- **WHEN** the chart is rendered with the command credential equal to the adapter, control-plane or state-read credential
- **THEN** the render fails, naming the two values

### Requirement: An unconfigured command credential authorizes nobody

An unset or empty command credential SHALL NOT mean that no authentication is required. It SHALL make the surface one that no caller can reach.

#### Scenario: The surface is unconfigured

- **WHEN** the command credential is unset or empty in the manager's environment
- **THEN** every `/command/*` request is refused with 503, whatever credential it carries or omits, and the body names the missing configuration

### Requirement: Each command is one route on one conversation

The surface SHALL serve exactly these routes. A command that changes a conversation SHALL be accepted and answered as `async-operations` states: `202` with an invocation id and a task id means accepted, never performed.

| Command | Route | Answer |
|---|---|---|
| close | `POST /command/conversations/{name}/close` | `202` |
| reopen | `POST /command/conversations/{name}/reopen` | `202` |
| delete | `POST /command/conversations/{name}/delete` | `202` |
| reset context | `POST /command/conversations/{name}/reset-context` | `202` |
| mark read or unread | `POST /command/conversations/read` | `200`, per entry |

Every request body SHALL be a JSON object carrying `actor`. A command naming a conversation MAY also carry `conversationId`, the system identity the caller last saw.

```
POST /command/conversations/chat-fox-tide/close
Authorization: Bearer <command credential>
{"actor": "operator-1", "conversationId": "c0ffee00-1111-2222-3333-444455556666"}

202
{"ok": true, "invocationId": "inv-41", "taskIds": ["task-41"]}
```

The surface SHALL serve no other route. A route it has no handler for SHALL answer 404.

#### Scenario: A close is accepted before it is done

- **WHEN** a caller closes a live conversation
- **THEN** the reply is `202` with the invocation and task ids, and the conversation reaches `Closed` when the task succeeds

#### Scenario: An unknown route is not served

- **WHEN** a caller holding the command credential requests a route this surface has no handler for
- **THEN** the manager responds 404 and no other kind is read or modified

#### Scenario: A stale identity is refused

- **WHEN** a command carries a `conversationId` and the live conversation under that name has a different one
- **THEN** the manager responds 409 naming both identities and performs nothing

#### Scenario: A name with no conversation is refused

- **WHEN** a command names a conversation that does not exist
- **THEN** the manager responds 404 naming it

### Requirement: Every command carries who acted

Every command SHALL carry `actor`, an OPAQUE string the caller supplies from its own authentication. The manager SHALL NOT parse, derive or verify it. It SHALL be 1 to 256 bytes of printable characters with no control characters.

The manager SHALL record the actor against the command. It SHALL write it on the command's task record, on the activity event the command emits and in the manager's log. It SHALL NOT write it onto the `Conversation` record.

A command with no actor, or an invalid one, SHALL be refused with 400 naming `actor`, and nothing SHALL be enqueued or written.

#### Scenario: The actor is recorded

- **WHEN** a close is accepted with `actor` `operator-1`
- **THEN** the task record, the activity event and the log line for that close name `operator-1`

#### Scenario: A missing actor is refused

- **WHEN** a command arrives with no `actor`
- **THEN** the manager responds 400 with a reason naming `actor` and no task is enqueued

#### Scenario: An oversized actor is refused

- **WHEN** a command carries an actor longer than 256 bytes
- **THEN** the manager responds 400 naming the bound and nothing is written

#### Scenario: The conversation record holds no actor

- **WHEN** a conversation is closed, reopened or reset by a command
- **THEN** the `Conversation` record carries no field naming the actor

### Requirement: Reach is the whole install, stated by the credential

A caller holding the command credential SHALL be able to act on any conversation in the install. Reach SHALL NOT be a binding, because the caller is not a channel and holds no thread.

The reach SHALL be taken from the credential and never from the request. A request field SHALL NOT widen or narrow it.

An application holding the credential SHALL own any narrower rule. The manager SHALL record the actor against each command so a narrower rule is auditable.

#### Scenario: An observed conversation can be acted on

- **WHEN** a caller closes a conversation that none of the caller's own surfaces holds a thread on
- **THEN** the manager accepts the close, because no binding limits a command

#### Scenario: A request cannot narrow or widen reach

- **WHEN** a request carries a field naming a channel or a scope
- **THEN** the manager ignores it and the reach is unchanged

### Requirement: Close ends a conversation

The close command SHALL end the named conversation through the one close implementation `conversation-close` owns. The farewell, the cascade to live descendants and the teardown SHALL be identical to those of a typed `/close`.

A close MAY carry `reason`, with the semantics `conversation-close` gives a reason. A close of a conversation that is already `Closed` SHALL be refused with 409 naming its phase.

The close command SHALL be the only external close verb. No channel route and no signal field SHALL close a conversation. A typed `/close` in a thread remains a person's message that the manager interprets, under `conversation-close`.

#### Scenario: A command close equals a typed close

- **WHEN** a conversation is closed by the command and another by a typed `/close`
- **THEN** both receive the farewell on every bound thread, are archived, release their pod and capacity, and cascade to live members the same way

#### Scenario: Closing a closed conversation is refused

- **WHEN** a close names a conversation in phase `Closed`
- **THEN** the manager responds 409 naming the phase and performs no second close

#### Scenario: A working conversation is closed on request

- **WHEN** a close names a conversation in phase `Working`
- **THEN** the in-progress run is abandoned with the existing farewell, because the command carries no working-conversation policy

### Requirement: Reopen returns a closed conversation to idle

The reopen command SHALL return a `Closed` conversation to `Idle` as `conversation-close` states. A conversation that is not `Closed` SHALL be refused with 409 naming its phase. A reopen whose profile or channel no longer exists SHALL be refused with 409 naming the missing object.

#### Scenario: A closed conversation is reopened

- **WHEN** a caller reopens a closed conversation whose references still exist
- **THEN** the reply is `202`, the conversation returns to `Idle`, and every bound thread is told once

#### Scenario: A live conversation is not reopened

- **WHEN** a reopen names a conversation in phase `Idle`
- **THEN** the manager responds 409 naming the phase and changes nothing

#### Scenario: A missing reference is named

- **WHEN** a reopen names a conversation whose profile was deleted
- **THEN** the manager responds 409 naming the profile and the conversation stays `Closed`

### Requirement: Delete removes only a conversation that is already closed

The delete command SHALL remove a conversation that is already `Closed`. It SHALL refuse any other with 409 naming the missing step, and it SHALL NOT close the conversation as a side effect. A delete cascades to already-closed descendants as `conversation-close` states.

#### Scenario: A closed conversation is deleted

- **WHEN** a caller deletes a closed conversation
- **THEN** the reply is `202` and each bound thread receives a `delete-conversation` operation

#### Scenario: A live conversation is refused without being closed

- **WHEN** a delete names a conversation in phase `Working`
- **THEN** the manager responds 409 naming that it must be closed first, enqueues no task and does not close it

### Requirement: Reset-context clears a conversation's memory and says so

The reset-context command SHALL clear the conversation's runtime context handle under both its current and its retired spelling. It SHALL record a `ContextContinuity=False` condition naming the operator as the cause. It SHALL announce itself on every bound thread.

A conversation carrying no handle SHALL be reported as success with nothing cleared, never as a failure.

#### Scenario: A reset conversation is told it starts fresh

- **WHEN** a caller resets the context of a conversation that carries a handle
- **THEN** the handle is cleared under both spellings, the condition names the operator, and every bound thread is told

#### Scenario: Nothing to clear is success

- **WHEN** a caller resets the context of a conversation that carries no handle
- **THEN** the task succeeds, reports that nothing was cleared, and records no error

### Requirement: Mark read and mark unread keep the read-state rules

`POST /command/conversations/read` SHALL carry `actor` and a list of entries. An entry SHALL name `conversation`, `channel` and `readAt`, and MAY carry `reader` and `rewind`. An entry with `rewind: true` is mark unread.

```
POST /command/conversations/read
{"actor": "operator-1",
 "reads": [{"conversation": "chat-fox-tide", "channel": "console",
            "readAt": "2026-08-13T10:12:04Z", "reader": "sha256:9f2a"}]}

200
{"results": [{"conversation": "chat-fox-tide", "channel": "console", "outcome": "marked"}],
 "marked": 1, "skipped": 0, "failed": 0}
```

The semantics are those of `conversation-read-state`, unchanged:

- A batch holds 1 to 50 entries, else it is refused whole with 400.
- A watermark at or before the stored one is `skipped`, a watermark past the manager's clock is clamped.
- A mixed batch answers `200` with one `marked`, `skipped` or `failed` outcome per entry.
- `reader` is an opaque key, and one containing `@` is refused with 400.
- A rewind with no `reader` is refused with 400 reading `rewind requires a reader`.

An entry naming a channel the conversation holds no thread on SHALL be `failed` with a reason naming the channel.

#### Scenario: A read is marked

- **WHEN** a caller marks a conversation read on the `console` channel for one reader
- **THEN** that reader's watermark advances and no other reader's does

#### Scenario: A mark unread rewinds one reader

- **WHEN** an entry with `rewind: true` names a reader whose mark is at T2 and a `readAt` of T1
- **THEN** that reader's mark is T1 and the channel-wide mark and every other reader are unchanged

#### Scenario: An oversized batch is refused

- **WHEN** a batch carries more than 50 entries
- **THEN** the manager responds 400 and writes nothing

#### Scenario: A channel with no thread fails its entry

- **WHEN** an entry names a channel the conversation holds no thread on
- **THEN** that entry is `failed` naming the channel and the other entries are still processed

#### Scenario: An identity-shaped reader is refused

- **WHEN** an entry carries a `reader` containing `@`
- **THEN** the manager responds 400 and writes nothing

### Requirement: The surface has no batch verb

The command surface SHALL NOT offer a command that acts on many conversations, other than the read batch above. A caller closing or deleting several conversations SHALL issue one command per conversation.

Each SHALL be its own invocation, so each has its own task, outcome and attribution.

#### Scenario: A caller closes three conversations

- **WHEN** a caller closes three conversations
- **THEN** three close commands are accepted, each with its own invocation id, and each is performed and recorded on its own

### Requirement: A refusal names its reason

Every refusal on `/command/*` SHALL carry a JSON body with one `error` string that names the reason in terms the caller can act on.

| Status | Reason |
|---|---|
| 400 | a body that is not JSON, a missing or invalid `actor`, an invalid read entry, an empty or oversized batch |
| 401 | a missing or wrong credential |
| 404 | a conversation that does not exist, or a route with no handler |
| 409 | a precondition not met: wrong phase, a missing step, a missing reference, a stale `conversationId` |
| 503 | the surface is unconfigured |

```
409
{"error": "conversation \"chat-fox-tide\" is Working: close it before deleting it"}
```

#### Scenario: A refusal reads as a reason

- **WHEN** any command is refused
- **THEN** the body names the cause and, for a 409, the step the caller can take

#### Scenario: The body is always JSON

- **WHEN** a command is refused with any of 400, 401, 404, 409 or 503
- **THEN** the body is a JSON object with an `error` string
