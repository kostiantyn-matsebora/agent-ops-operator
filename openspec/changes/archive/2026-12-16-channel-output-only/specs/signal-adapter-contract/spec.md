## ADDED Requirements

### Requirement: A reply is a chat signal that addresses its conversation by id

A person's reply in a thread the manager bound SHALL reach the manager as a `chat` signal on `POST /signal/inbound`, and by no other route. The signal SHALL carry:

| Field | Value |
|---|---|
| `kind` | `chat` |
| `initiationId` | the `correlationId` of the conversation, propagated verbatim |
| `conversationId` | the conversation's `ID`, its unique system identity and never its `Name` |
| `labels["agentops.dev/channel"]` | the `Channel` the thread belongs to |
| `signalId` | the delivery's own id, different for every message |

A reply carries BOTH ids. The `initiationId` is the conversation's `correlationId`, unchanged from `ADP-2`. The `conversationId` field ADDRESSES the conversation. It is a first-class field of the signal and not a label, because a label is metadata and the address is part of the signal's meaning.

A signal whose `conversationId` is absent or null is UNADDRESSED. Every initial signal, a new request or any other kind, is unaddressed and routes exactly as today.

Addressing is a plain lookup by ID, as `/<pipeline> <task>` addressing is a plain `Get` with no claim check and no Ready check. A claim (`signalSourceRefs`) only decides who answers UNADDRESSED input. So no claiming Pipeline check, no `pipelineRef` check and no disambiguation among conversations that share a `correlationId` applies.

`MGR-2` is UNCHANGED for unaddressed signals. An addressed signal bypasses it exactly as addressing already does.

A reply SHALL be appended to the conversation it addresses as an input once the validation below passes.

#### Scenario: A reply reaches a conversation another source opened

- **WHEN** an alert source opened a conversation bound to the `home-ops` channel and a person replies in its thread, producing a chat signal that carries its `correlationId` as `initiationId`, its `ID` as `conversationId` and the channel label `home-ops`
- **THEN** the reply is appended to that conversation as an input, though the chat source is claimed by no Pipeline that opened it

#### Scenario: A reply needs no claim

- **WHEN** a reply is posted to a chat source no Ready Pipeline claims
- **THEN** it is still appended to the conversation it addresses, and no `unclaimed` drop is recorded

#### Scenario: The identity tells conversations of one correlation id apart

- **WHEN** two conversations share one `correlationId` and a reply carries the `conversationId` of the older one
- **THEN** the reply addresses the older conversation and is never appended to the newer one

#### Scenario: A chat signal without the field is a new request

- **WHEN** a chat signal carries no `conversationId`
- **THEN** it is routed as a new request under `chat-signal-origination` and `MGR-2`, even when its `initiationId` equals a conversation's `correlationId`

### Requirement: The `conversationId` field has a schema, a kind rule and a compatibility line

`conversationId` SHALL be an OPTIONAL field of a normalized signal. Absent and `null` SHALL both mean unaddressed. A value that is not a string, or is an empty string, SHALL refuse the WHOLE batch with `400` naming `conversationId`, before anything is enqueued.

The field SHALL be accepted on a `chat` signal only. On any other `kind` the batch SHALL be refused with `400` naming `conversationId`. That is the smaller surface, and it exposes an adapter's mistake at once where silent ignoring would hide it.

```
{"source": "telegram", "signals": [{
  "kind": "chat",
  "initiationId": "alert-node-down",
  "conversationId": "c0ffee00-1111-2222-3333-444455556666",
  "signalId": "tg-4711-9",
  "labels": {"agentops.dev/channel": "home-ops"},
  "payload": "restart it"
}]}
```

`agentops.dev/channel` stays a LABEL and stays REQUIRED on a chat signal (`LANE-2`).

COMPAT: a manager older than `2.7.0` ignores the unknown field (`COMPAT-2`) and would treat the reply as a NEW REQUEST. A signal adapter that sends replies SHALL NOT send one to such a manager.

Every response on `/signal/*` SHALL carry the header `X-Agentops-Signal-Contract`, naming the contract version the manager implements.

- An adapter SHALL send a reply only after it has seen the header at `2.7.0` or later.
- A response without the header comes from an older manager.
- The changelog and the migration steps SHALL state this.

#### Scenario: A response names the contract version

- **WHEN** an adapter posts to `/signal/inbound` or reads `/signal/threads`
- **THEN** the response carries `X-Agentops-Signal-Contract` with the manager's signal contract version

#### Scenario: An older manager sends no header

- **WHEN** an adapter receives a `/signal/*` response with no `X-Agentops-Signal-Contract` header
- **THEN** it treats the manager as older than `2.7.0` and posts no reply to it

#### Scenario: A non-string value is refused

- **WHEN** a chat signal carries `conversationId: 42`
- **THEN** the manager responds 400 naming `conversationId` and enqueues nothing from the batch

#### Scenario: An empty string is refused

- **WHEN** a chat signal carries `conversationId: ""`
- **THEN** the manager responds 400 naming `conversationId`

#### Scenario: Null is unaddressed

- **WHEN** a chat signal carries `conversationId: null`
- **THEN** it is accepted and routes as an unaddressed signal

#### Scenario: Another kind refuses the field

- **WHEN** an `alert` signal carries a `conversationId`
- **THEN** the manager responds 400 naming `conversationId`

### Requirement: The manager validates a reply in a fixed order and names the refusal

The manager SHALL validate a reply in this order. The first failing step drops the signal with its reason recorded on its `Signal`. No input SHALL be appended and no conversation SHALL be created.

| Step | Check | Reason on failure |
|---|---|---|
| 1 | a conversation with that `conversationId` exists | `conversation_unknown` |
| 2 | its `correlationId` equals the signal's `initiationId` | `correlation_mismatch` |
| 3 | the conversation is not `Closed` | `conversation_closed` |
| 4 | the conversation holds a binding on the channel the `agentops.dev/channel` label names | `channel_not_bound` |

The binding is membership and authorisation proof and drives echo exclusion. It SHALL NOT be used to find the conversation.

#### Scenario: An unknown id is dropped

- **WHEN** a reply carries a `conversationId` no conversation holds
- **THEN** it is dropped as `conversation_unknown` and no conversation is created

#### Scenario: A mismatched correlation id is dropped

- **WHEN** a reply's `initiationId` differs from the addressed conversation's `correlationId`
- **THEN** it is dropped as `correlation_mismatch` and no input is appended

### Requirement: A reply is never suppressed by cooldown

The manager SHALL NOT apply a source's cooldown to a signal it recognizes as a reply. A reply SHALL NOT open a cooldown window, and a window an earlier signal opened SHALL NOT drop a reply.

Two replies in one thread share an `initiationId` by design. They are told apart by their `signalId`. A source's cooldown continues to apply to every other signal exactly as before, including a chat origination.

#### Scenario: A second reply is delivered

- **WHEN** a person sends two replies in one thread on a chat source whose `cooldownHours` is 6
- **THEN** both are appended to the conversation and neither is dropped as a repeat

#### Scenario: A reply does not start a window

- **WHEN** a reply is appended
- **THEN** no cooldown window for its `initiationId` is opened by it

#### Scenario: An origination is still bound by cooldown

- **WHEN** two chat originations on a source with a non-zero cooldown carry the same `initiationId`
- **THEN** the second is dropped by cooldown as before

### Requirement: A reply is delivered to every bound channel except the one it came from

The `agentops.dev/channel` label SHALL name the surface a reply entered on, and that name SHALL drive echo exclusion. The manager SHALL deliver the reply to every bound channel except the named one, unless the named channel's adapter declares `echoesOwnMessages: false`. The decision is per destination.

A label naming a channel the addressed conversation holds no thread binding on SHALL be dropped with reason `channel_not_bound`, no input SHALL be appended, and the reason SHALL be recorded on its `Signal`.

#### Scenario: The origin surface does not get its own message back

- **WHEN** a reply labelled `home-ops` arrives for a conversation bound to `home-ops` and `console`
- **THEN** `console` receives it as a `relay` message and `home-ops` does not

#### Scenario: A surface without a transport echo gets its message back

- **WHEN** a reply labelled `console` arrives and the console adapter declares `echoesOwnMessages: false`
- **THEN** the console receives its own user's message and renders it

#### Scenario: A label naming an unbound channel is dropped

- **WHEN** a reply's label names a channel the conversation holds no thread on
- **THEN** the signal is dropped with reason `channel_not_bound` and the conversation receives no input

### Requirement: The busy-ack and the loop guard keep their meaning on the signal lane

A reply that arrives while the conversation has a unit in flight SHALL be queued serially behind it, and the manager SHALL emit a busy-ack to every bound channel as it does for any input.

The manager SHALL refuse a reply whose origin surface is its own target conversation, the shape a self-feeding loop takes. The signal SHALL be dropped with reason `self_input` and no input SHALL be appended.

A signal adapter SHALL NOT post, as a chat signal, anything it received as an operation. It SHALL NOT re-ingest its own outbound posts.

#### Scenario: A reply to a busy conversation is queued and acknowledged

- **WHEN** a reply arrives while a unit is in flight
- **THEN** it is appended behind that unit and a busy-ack operation is emitted

#### Scenario: A self-input is refused

- **WHEN** a reply's origin surface is the conversation it targets
- **THEN** the signal is dropped with reason `self_input` and no input is appended

### Requirement: A reply for a closed conversation is refused, not rerouted

A reply that addresses a `Closed` conversation by its `conversationId` SHALL NOT open a conversation and SHALL NOT be routed to another one that shares its `correlationId`.

The signal SHALL be dropped with reason `conversation_closed`, it SHALL append no input, and the labelled surface SHALL be told as `conversation-close` states.

#### Scenario: A reply to a closed conversation opens nothing

- **WHEN** a reply arrives for a conversation in phase `Closed`
- **THEN** no conversation is created, no input is appended, and the `Signal` records `conversation_closed`

### Requirement: A signal adapter resolves a thread to its correlation id through the contract

The manager SHALL serve `GET /signal/threads?channel=<name>&threadId=<id>` to the master adapter token and to a derived signal-adapter token. A found thread SHALL answer `200` with the conversation's `conversationId` and `correlationId`, and nothing else. An adapter needs BOTH to post a reply.

A caller that already reads the conversation through its state access, as the console does, needs no lookup.

```
GET /signal/threads?channel=home-ops&threadId=4711
200
{"conversationId": "c0ffee00-1111-2222-3333-444455556666", "correlationId": "alert-node-down"}
```

| Status | Meaning |
|---|---|
| `404` | no conversation holds that thread on that channel, naming both |
| `409` | the conversation predates correlation ids, so a reply cannot be routed, naming that reason |
| `400` | a missing parameter, naming it |

A `Closed` conversation SHALL be answered normally. Refusing its reply is the manager's decision at the reply, not the lookup's. An adapter SHALL treat a `404` as a message to drop and SHALL NOT post a signal for it.

The route SHALL change nothing and SHALL be served by every replica.

#### Scenario: A thread resolves to its ids

- **WHEN** a signal adapter looks up a thread a conversation holds
- **THEN** it receives that conversation's `conversationId` and `correlationId` and no other field

#### Scenario: An unknown thread is not guessed

- **WHEN** a signal adapter looks up a thread no conversation holds
- **THEN** the manager responds 404 naming the channel and the thread, and the adapter posts no signal

#### Scenario: A conversation without a correlation id says why

- **WHEN** the lookup finds a conversation created before correlation ids existed
- **THEN** the manager responds 409 naming that reason

#### Scenario: A channel token does not open the lookup

- **WHEN** a derived channel-adapter token is presented on `/signal/threads`
- **THEN** the manager responds 401

## MODIFIED Requirements

### Requirement: Normalized signals enter through one inbound endpoint
The manager SHALL expose `POST /signal/inbound` (non-leader-gated) accepting `{source, signals: [{initiationId, conversationId?, signalId?, labels, title?, payload?, kind?, severity?}]}` where `kind` is `alert` (default), `job`, `task`, or `chat`.

`initiationId` is the sender-minted correlation id and is REQUIRED on every signal. "These N signals are one problem" is decided wherever the id was minted, the sender or its adapter, never by the manager.

`severity` is OPTIONAL. When present, it SHALL be one of exactly `critical`, `error`, `warning`, or `info`, the vocabulary `signal-severity` owns. Absent SHALL mean unrated, the only state a signal carried before this field existed.

A signal carrying any other value SHALL be refused with `400` naming the four accepted values. Validation SHALL run before anything is enqueued, so a refused signal creates nothing.

Accepting a signal SHALL mean durably ENQUEUEING it for the `in.signal` consumer, which stores it as a `Signal` (`signal-persistence`), never routing it. The consumer makes no routing decision.

The manager's signal routing, which reads each `Signal` after the consumer stores it, routes it afterwards by pure id equality:

- an addressed `chat` signal, one carrying `conversationId` as `A reply is a chat signal that addresses its conversation by id` states, is appended to that conversation after validation, whichever Pipeline or Coordinator opened it
- any other (unaddressed) signal whose `initiationId` equals an OPEN conversation's `correlationId`, originated by the claiming pipeline, is appended as a recurrence
- otherwise a new conversation is created, adopting the `initiationId` as its `correlationId`

The manager hosts no signal transports of its own. Every signal reaches it through this endpoint, which SHALL be the ONLY way work originates from outside a chat surface, and the only way a person's reply reaches a conversation.

`kind: job` SHALL route as a job-lane input (task-style prompt) with recurrence-on-session, so later ticks resume the agent.

`kind: task` SHALL route as a task-lane input with NO recurrence-on-session, so each posted task is its own request rather than news about a standing one. Unlike `kind: chat` it SHALL NOT require a channel label, because replies reach the claiming Pipeline's channels.

`title` SHALL override the derived conversation title. Conversation binding requires the source's Ready `Pipeline` claim (the pipeline's channels + profile). A signal for an unwired source is accepted, then stored and dropped, its explicit reason recorded on its `Signal`, never on the response, unless it is an addressed reply, which needs no claim. Payloads SHALL be stored out-of-line (`ConversationInput`).

Delivery is at-least-once.

- A re-send carrying the same `signalId` is deduplicated at storage.
- A re-send without one is stored as a further `Signal`. The consumer makes it safe: a repeat inside the source's cooldown window is dropped, and one outside it is appended to the open conversation by equality reuse. A reply is never subject to the window.

#### Scenario: Claimed source fans out per its pipeline
- **WHEN** an adapter posts a signal for a source claimed by a Ready Pipeline binding two channels
- **THEN** the resulting conversation carries thread bindings for both pipeline channels and uses the pipeline's profile

#### Scenario: Unwired source drops with a reason
- **WHEN** an adapter posts a signal for a source no Ready Pipeline claims
- **THEN** the response reports it queued with no routing reason, no conversation is created, and its `Signal` records `Dropped` with reason `unclaimed`

#### Scenario: A repeated id lands on its open conversation
- **WHEN** a signal arrives whose `initiationId` equals an open conversation's `correlationId` for the claiming pipeline, outside the source's cooldown
- **THEN** the signal is appended to that conversation as a recurrence, and no new conversation is created

#### Scenario: A fresh id opens a fresh conversation
- **WHEN** a signal arrives whose `initiationId` matches no open conversation for the claiming pipeline
- **THEN** a new conversation is created with `correlationId` set to that id

#### Scenario: Distinct ids never merge
- **WHEN** two signals with different `initiationId` values arrive on one source while both conversations are open
- **THEN** each routes to its own conversation, and neither is appended to the other's

#### Scenario: Job-kind signal takes the task lane
- **WHEN** an adapter posts a signal with `kind: job`
- **THEN** the resulting input dispatches with the task/job prompt template, not the read-only investigation template

#### Scenario: Task-kind signal opens its own conversation
- **WHEN** two `kind: task` signals with different `initiationId` values are posted to one source
- **THEN** two conversations are created, each with a task-lane input, and the second does not resume the first

#### Scenario: A task needs no chat surface
- **WHEN** a `kind: task` signal is posted carrying no `agentops.dev/channel` label
- **THEN** it is accepted, and the conversation binds the claiming Pipeline's channels

#### Scenario: Unknown source rejected
- **WHEN** `/signal/inbound` names a SignalSource that does not exist
- **THEN** the manager responds 404 and enqueues nothing

#### Scenario: An unknown severity value is refused
- **WHEN** a signal is posted with `severity: fatal`
- **THEN** the manager responds 400 naming `critical`, `error`, `warning`, and `info`, and no task, `Signal`, conversation or input is created

#### Scenario: A valid severity is accepted
- **WHEN** a signal is posted with `severity: critical`
- **THEN** the manager accepts it and routes it exactly as a signal with no severity would route

#### Scenario: A reply is not a recurrence of the claiming pipeline
- **WHEN** a chat reply addresses an open conversation that a different Pipeline opened
- **THEN** it is appended to that conversation and no conversation is created for the claiming Pipeline

### Requirement: Adapters need no Kubernetes access
The contract SHALL carry everything a signal adapter needs: `GET /signal/sources?adapter=<t>` returns that type's sources with opaque `spec.config` and a `credentialEnvPrefix` locating projected credentials (Secret key `K` at env `<prefix>K`). `GET/PUT /signal/state/{source}/{key}` persists cursor state (manager-side, as SignalSource annotations) across restarts.

`POST /signal/sources/{name}/status` sets the source's Ready condition. `GET /signal/threads` resolves a thread a surface holds to its conversation's ids, so a surface that carries replies needs no read of any conversation record.

The prefix SHALL derive from projection metadata only, never Secret values or key enumeration.

#### Scenario: Adapter reads its sources through the contract
- **WHEN** an adapter lists `GET /signal/sources?adapter=cron`
- **THEN** it receives each `adapter: cron` source's name, raw config, and credential prefix without Kubernetes API access

#### Scenario: Cursor survives adapter restart
- **WHEN** an adapter PUTs state key `last-fire` and later restarts and GETs it
- **THEN** the previously written value is returned

#### Scenario: Invalid config surfaces on the source
- **WHEN** an adapter reports `ready: false` with a reason for a misconfigured source
- **THEN** the SignalSource's status carries a False Ready condition with that reason

#### Scenario: A reply surface resolves a thread without a state read
- **WHEN** a signal adapter that carries replies needs a thread's correlation id
- **THEN** it reads it through `/signal/threads` and holds no state-read access
