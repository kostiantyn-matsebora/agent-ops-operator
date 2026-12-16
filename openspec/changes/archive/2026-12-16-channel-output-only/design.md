## Context

See `proposal.md` for why. This page settles how.

A person's input reaches a conversation by two lanes today. The channel lane is `POST /channel/inbound`. The signal lane is a `chat` signal whose `initiationId` is the thread's `correlationId`. Each lane has its own echo exclusion, busy-ack and loop guard.

Three facts of the current system shape every decision below:

- Unaddressed routing is id equality, but `MGR-2` adds a provenance half. A recurrence matches only a conversation the **claiming** Pipeline opened. Addressing by name is a plain `Get` with no claim, and a reply now addresses by id the same way.
- `MGR-7` bounds a surface's reach by the **binding**. A command caller that is not a channel has no binding.
- `signals/telegram` and `channels/telegram` are separate processes. The first never sees an op, so it never sees a `correlationId`.

### The audit of specs naming a removed route

The proposal named the audit as the first task. The result:

| Spec | Disposition |
|---|---|
| `channel-adapter-contract` | delta: output only, 410 notice, wire value 4, four requirements removed |
| `signal-adapter-contract` | delta: reply lane, cooldown, echo, closed reply, thread lookup |
| `chat-signal-origination` | delta: new request or reply, typed command in a thread |
| `multi-channel-conversations` | delta: the label names the origin surface |
| `conversation-read-state` | delta: marks arrive by command |
| `conversation-close` | delta: closed-reply rule, one external close verb, reach |
| `console-adapter` | delta: reply as signal, commands, no channel write |
| `telegram-channel-adapter`, `telegram-ingest-router` | delta: the signal adapter carries replies |
| `console-application`, `console-live-runs`, `console-bulk-close` | delta: the writes named in them move |
| `coordination-loop` | delta: self-input guard restated for the signal lane |
| `async-operations`, `async-signal-ingest` | delta: `ingest-chat` retires, a reply is keyed on its root |
| `durable-chat-ops-broker` | delta: the excepted surface is the label's channel |
| `conversation-exit-command` | delta: `/exit` arrives as a reply signal |
| `contract-conformance-suite`, `end-to-end-testing` | delta: output-only conformance, reply flows |
| `state-read-surface` | no change: `/state/conversations/{name}` is a read, unrelated |
| `signal-persistence` | no change: it names `/signal/inbound`, which stays |

The new capability is `conversation-commands`.

## Goals / Non-Goals

**Goals:**

- One lane for a person's input, with one set of echo, busy-ack, loop and cooldown rules.
- A pure output channel contract, so a surface can be served by a consumer with no write identity.
- A command surface whose credential the console can hold and an adapter cannot.
- Every command attributed, every refusal named.

**Non-Goals:**

- Splitting the console process. `console-modular-architecture` starts after this change.
- A bulk command on the manager. Bulk stays the caller's loop.
- Any change to the ops payloads, acknowledgement, done report, stream or vocabulary.
- A general Control plane module. `/control-plane/*` stays as it is.

## Decisions

### D-a: Commands live on a new `/command/*` surface with a fourth credential

The routes are `/command/conversations/{name}/{close,reopen,delete,reset-context}` and `POST /command/conversations/read`. The credential is NEW. It is not the control-plane credential.

The chart renders it as its own Secret.

- The kubelet projects it into the manager.
- A caller that is a reconciler-owned workload, such as the console, gets a copy as a key of the Secret its channel already reads. A render test checks that the copies are equal.
- The manager reads no Secret. Unset means 503. Equal to another credential fails the render, as it does for the state-read credential.

Why not the control-plane credential:

- The console's backend will hold it, and the console faces a browser through an auth proxy. A control-plane token there would let a console compromise edit configuration.
- A future Control plane module will hold the control-plane token. It would gain the power to close and delete every conversation for no reason.
- `control-plane-api` says the surface writes only the kinds it hosts and its placeholder is scaffolding. Conversation commands are runtime operations on live work, a different blast radius.

Rejected:

| Alternative | Why not |
|---|---|
| Hosting the verbs under `/control-plane/*` | merges configuration reach with live-work reach in one token |
| Reusing the adapter credential on a new prefix | an adapter is the thing this change removes write reach from |
| A route per caller, each with its own credential | no second caller exists, add one when it does |
| Verbs on `/state/*` with the state-read credential | that credential is read-only by definition |

### D-b: Six commands, singular, with reach stated by the credential

| Command | Route | Answer |
|---|---|---|
| close | `POST /command/conversations/{name}/close` | `202` |
| reopen | `POST /command/conversations/{name}/reopen` | `202` |
| delete | `POST /command/conversations/{name}/delete` | `202` |
| reset context | `POST /command/conversations/{name}/reset-context` | `202` |
| mark read, mark unread | `POST /command/conversations/read` | `200`, per entry |

Mark unread is the existing rewind: an entry with `rewind: true`. The `READ-1` to `READ-6` rules move unchanged. An entry names `conversation` and `channel` in place of `threadId`.

Reach is the whole install. `MGR-7` made the binding the proof that a surface belongs to a conversation. A caller holding the command credential is an operator application, not a member. It is bounded by the credential and audited by `actor`.

A command MAY carry `conversationId`. A stale one is refused `409`. A name can be reused, and a delete aimed at a name must not hit another life.

Delete keeps `MGR-8`: already `Closed` only, `409` naming the missing step, no close as a side effect. A close of a closed conversation is `409` too.

Bulk close and bulk delete stay in the console. The 50-name bound, the explicit list and the per-item outcomes are console policy. Each item is one command, one invocation, one attribution.

Rejected:

| Alternative | Why not |
|---|---|
| A caller-named channel as the reach | the reach would be taken from the request, which `MGR-7` forbids |
| Keep the binding as the reach | the console must act on conversations it only observes |
| A bulk route on the manager | moves console policy into the manager and breaks one-invocation-one-outcome |
| Reading marks by `threadId` | the caller would need the thread, and the manager already resolves channel to binding |

### D-c: Attribution is an opaque `actor` in the body

Every command carries `actor`, 1 to 256 printable bytes. The manager never parses or verifies it. The caller supplies it from its auth proxy.

It is recorded on the command's task record, on the activity event and in the log. It is NOT written to the `Conversation` record, so a durable object never holds a person's identity. The task record is the bounded home, retained as the bus retains tasks.

A missing or invalid actor is `400` naming `actor`, with nothing enqueued.

Rejected: a header (hidden from the body examples and from a batch), the actor on the conversation status (a durable identity on a CR), and defaulting a missing actor to the caller's credential name (an unattributed write that looks attributed).

### D-d: The reply as a signal

**(1) Cooldown.** A reply is never subject to cooldown and never opens a window.

Two replies share an `initiationId` by design. The chat default of 0 is not enough, because a source can be configured with a non-zero `cooldownHours`. Originations keep their cooldown.

**(2) Echo exclusion.** The required `agentops.dev/channel` label names the origin surface and drives exclusion. The `echoesOwnMessages: false` exception is unchanged and per destination.

A label naming a channel the conversation is not bound to is dropped as `channel_not_bound`. The binding is the proof of membership, as `MGR-7` once was. It never finds the conversation.

**(3) Busy-ack and loop guard.** A reply on a busy conversation queues serially and acks every bound channel.

A reply whose origin is its own target conversation is dropped as `self_input`. An adapter never posts an op it received back as a signal. `ADA-5` and `IN-3` move to the signal contract in these words.

**(4) How a separate signal adapter learns the id.** A new read on the signal contract: `GET /signal/threads?channel=<name>&threadId=<id>`. It answers `conversationId` and `correlationId` and nothing else. The adapter needs BOTH to post a reply.

`404` means drop and post nothing. `409` means the conversation predates correlation ids. A caller that already reads the conversation through its state access, as the console does, needs no lookup.

Rejected:

| Alternative | Why not |
|---|---|
| The state read surface with `stateAccess: true` | it opens every conversation, every run and every input to a chat adapter, far wider than one id |
| The channel adapter forwards ops to the signal adapter | two processes sharing a mapping the manager already owns, lost on restart |
| The channel adapter stays the poster, on a signal token | it would hold a write identity again, which is the point of the change |
| The reply carries `threadId` and the manager resolves it | the manager would then compare a transport id, and the reply would not address by identity |
| A second `correlationId` stored in `/channel/state` | the signal token cannot read channel-scoped state |

**(5) A reply addresses by id and needs no claim.** See D-i.

### D-e: A reply to a closed conversation is refused with a notice

A reply addresses a conversation that is `Closed`. Without a rule, a lookup by `correlationId` would skip it and open a new conversation under the same id. That is the silent outcome to avoid.

The rule: the signal is dropped as `conversation_closed`. No input, no conversation, no reopen.

The surface gets a notice on its thread that the conversation is closed and can be reopened, naming where. Telegram has no reopen control, so the notice names the console.

Reopen stays a separate verb, because it re-establishes threads on every bound surface.

The `conversationId` field addresses a conversation. The `ID` is the identity and the `Name` is reusable, so a reply to an old closed thread is never routed to a newer conversation that reuses the `correlationId`.

Rejected: opening a new conversation (breaks "closed is inert" and forks history), reopening on reply (a stray message makes a lifecycle decision), and dropping silently (the exact failure `conversation-close` already forbids for a closed thread).

### D-f: Versioning and removal

| Contract | From | To | Why |
|---|---|---|---|
| channel adapter | 3.0.0 | 4.0.0 | an adapter that called a removed route stops conforming |
| signal adapter | 2.6.0 | 2.7.0 | one lookup and one field required of a reply, so a signal adapter that posted replies without the field now posts new requests |
| channel wire `contract` | `3` | `4` | the obligations changed |

A removed route answers `410` with `{error, replacement}` for one manager release, then `404`. A request with no valid token still gets `401`, so the notice leaks nothing.

The wire value `3` is accepted for that same release and refused after it with the existing `400`. The ops payloads did not change.

Refusing `3` at once would break an adapter that never called a removed route. A `3` adapter that did call one gets a precise `410`.

Rejected: refusing `3` immediately (breaks output-only adapters for nothing), permanent `410` (an unknown route should be `404`, and a retired name should not be kept alive), and `404` at once (no way to tell an operator what to do).

COMPAT changes: `COMPAT-2` still tells the manager to ignore unknown fields in a completion. The signal page's `COMPAT` gains a line that an older manager ignores `conversationId` and treats the reply as a NEW REQUEST.

So a new adapter MUST NOT send replies to a manager older than 2.7.0.

Every `/signal/*` response carries `X-Agentops-Signal-Contract` with the manager's version. An adapter posts a reply only after it has seen `2.7.0` or later. A response with no header is an older manager.

Rejected: probing `GET /signal/threads` for a `404` (an unrelated `404` reads the same, and a wrong guess is a silent new conversation).

The version is `2.7.0` and not `3.0.0`. The field is additive, and only a new adapter that replies to an old manager is affected. The header covers that case.

### D-g: The console migrates in place

The console keeps one process and two adapter identities, and gains a third credential.

| Write | Identity |
|---|---|
| new conversation | its signal identity, `POST /signal/inbound` |
| reply | its signal identity, a chat signal with the conversation's `correlationId`, its own `ID` as the `conversationId` field and `agentops.dev/channel: console` |
| close, reopen, delete, reset, mark read or unread | the command credential, `actor` from forward-auth |
| ops stream, acknowledgement | its channel identity |
| reads | its channel identity, through `spec.stateAccess` |

`spec.stateAccess: true` is unchanged. This change adds no read. The console reads the conversation through its state access, so it needs no thread lookup. The console adapter declares `echoesOwnMessages: false` so its own users' messages come back and confirm the pending one.

Without the command credential the console serves every read and shows every write as unavailable. A write without a forwarded identity is refused `403` by the console, as bulk close already is.

### D-h: Telegram

The router forwards **every** message and selection to `signals/telegram`. It no longer classifies by topic presence and no longer pushes to `channels/telegram`.

`signals/telegram` splits by topic presence. No topic is a new request. A topic is a reply: it filters chat and approver, looks the topic up, posts a chat signal with both ids, and posts nothing on a `404`.

`channels/telegram` becomes output only. It keeps the router's offset, which is its cursor state. The signal adapter stays credential-free.

Rejected: classifying in the router with a manager call (the router reads nothing from the manager by design), and keeping the channel adapter as the topic receiver with a signal token (the write identity returns).

### D-i: A reply addresses a conversation by ID

A reply is a chat signal carrying BOTH ids. Its `initiationId` equals the conversation's `correlationId`, as `ADP-2` says. A NEW FIRST-CLASS OPTIONAL FIELD `conversationId` carries the conversation's `ID`, its unique system identity and never its `Name`. It is not a label.

For an initial signal the field is absent or null. A signal without it routes exactly as today and `MGR-2` is UNCHANGED.

A signal carrying the field ADDRESSES that conversation. It is a plain lookup by ID, as `/<pipeline> <task>` is a plain `Get` with no claim check and no Ready check. A claim (`signalSourceRefs`) only decides who answers UNADDRESSED input.

So there is no claiming-Pipeline check, no `pipelineRef` check and no disambiguation among conversations that share a `correlationId`. An addressed signal bypasses `MGR-2` exactly as addressing already does.

The manager validates in a fixed order and names each refusal:

| Step | Check | Reason on failure |
|---|---|---|
| 1 | a conversation with that ID exists | `conversation_unknown` |
| 2 | its `correlationId` equals the `initiationId` | `correlation_mismatch` |
| 3 | it is not `Closed` | `conversation_closed`, with the notice of D-e |
| 4 | it holds a binding on the channel the required label names | `channel_not_bound` |

The binding is membership and authorisation proof and drives echo exclusion. It never finds the conversation. No step opens a new conversation. Cooldown exemption, echo exclusion, busy-ack and the `self_input` guard are as D-d states.

The field is accepted on a chat signal only. On another kind the batch is refused `400` naming `conversationId`.

That is the smaller surface, and it shows an adapter's mistake at once. A non-string or empty value is refused `400` naming the field.

`agentops.dev/channel` stays a LABEL (`LANE-2`) and stays required on a chat signal.

`chat-signal-origination` said no chat-specific routing branch exists. The branch is keyed on a field only a reply carries, and it narrows nothing for other kinds. The sentence is replaced in the delta.

Rejected:

| Alternative | Why not |
|---|---|
| `correlationId` plus pipeline provenance (today's `MGR-2`) | ambiguous when conversations share an id, and the opener's Pipeline differs from the chat source's claimant |
| `correlationId` plus thread binding (the first draft's D-i) | ambiguous when conversations share an id on one channel, and it made the binding find the conversation |
| A label instead of a field | a label is metadata, and the address is part of the signal's meaning |
| Requiring the chat source to be claimed by the opening Pipeline | replies to alerts silently become new conversations |
| A `threadId` on the signal | see D-d |

### D-j: A typed `/close` or `/exit` is a reply the manager interprets

The text is a person's. The manager decides what it means, so a surface needs no command knowledge. Membership is proven by the channel binding of the addressed conversation. This keeps the typed commands working on every surface with no change.

The ordering key of a reply is the root of the conversation it addresses, so a typed `/close` and the replies around it run in order. The accept step resolves the match by a cheap read.

## Risks / Trade-offs

- **[A signal token can probe thread ids]** The lookup answers any channel to any signal adapter. A guessed Telegram topic id yields a `correlationId`. → The answer holds two ids only, `404` is uniform for unknown and unbound, and a signal adapter already posts any id it chooses. Scoping by channel is an open question.
- **[Reply routing is wider than a recurrence]** A reply reaches a conversation whatever opened it. → The id must exist and match, and the channel label must name a bound channel, or the reply is dropped with a named reason.
- **[A command's reach is the whole install]** A leaked command credential can close and delete any conversation. → It is held only by the console, opens nothing else, is rendered separately and every call names an actor. Delete still needs a prior close.
- **[A new adapter replies to an older manager]** The older manager ignores `conversationId` and opens a new conversation. → The adapter sends a reply only after it has seen the `X-Agentops-Signal-Contract` header at `2.7.0` or later, and the changelog says never to send replies to an older manager.
- **[An accept-time read keys a reply]** The accept step gains a cheap index read. → It is the same class of read as the cascade tree at accept.
- **[A third-party adapter breaks]** → The `410` names the replacement, the changelog states the steps, `3` is served for one release.
- **[Closed-thread notices on Telegram]** A closed topic may refuse a post. → The manager sends it through the ordinary `send`, and a failure is final and re-derived as any send is.
- **[Scenario names outlive their text]** The archive tool keeps a requirement's old scenario names, so a few names say "inbound" over bodies that now say "reply". → Accepted. A later rename change can tidy them.

## Migration Plan

1. Ship the manager. It serves `/command/*`, `/signal/threads` and the reply rules, answers the five retired routes `410`, and accepts wire `3` and `4`.
2. Ship `signals/telegram` with the reply lane, and the router forwarding every update to it. Roll the router and the signal adapter together. Roll `channels/telegram` as output only.
3. Ship the console with replies as signals and commands on the credential. Render the credential Secret in the chart and project it into the manager and the console.
4. Third-party adapters follow the changelog: post replies as chat signals with the `conversationId` field, never to a manager older than 2.7.0, drop the verbs and the read report, declare `contract=4`.
5. One release later the retired routes become `404` and wire `3` is refused.

Rollback: the retired routes only answer `410`, so a rollback is a manager downgrade with the previous adapters. The credential Secret is additive.

The contract documents change as follows. IDs are named so the documentation task can be exact.

| ID | Page | Change |
|---|---|---|
| `IN-1` to `IN-4` | channel | removed with `POST /channel/inbound` |
| `ADA-5` | channel | reworded: never re-ingest an outbound post as a signal |
| `ADA-14` | channel | reworded: a channel adapter posts no reply, the signal adapter propagates |
| `MGR-6.1` | channel | reworded: the origin is the signal's channel label |
| `MGR-7`, `MGR-8` | channel | moved to `conversation-commands` |
| `READ-1` to `READ-6` | channel | moved to `conversation-commands` |
| `MGR-2` | signal | unchanged for unaddressed signals, an addressed reply bypasses it, and gains the cooldown exemption |
| `LANE-2` | signal | unchanged, the channel label stays a required label, and the four drop reasons join it |
| new | signal | the optional `conversationId` field, its schema rule and its compat line |
| `ADP-2` | signal | gains the thread lookup as the way a thread's id is learned |
| new | signal | `GET /signal/threads` and its status codes |

## Open Questions

Settled with the owner and moved into the decisions above:

- `/signal/threads` keeps its width, which is two ids and no more, and no link from a source to a channel is added.
- The thread lookup stays on the signal contract, not on the state surface.
- The signal contract version is `2.7.0`, with the `X-Agentops-Signal-Contract` header.

Still open:

1. **The console's skip of observed conversations.** `console-bulk-close` still skips a conversation the console holds no thread on. The manager would now accept it. Whether the console widens its own rule is a product choice, left unchanged here.
2. **Which release is the grace.** The delta says one manager release. The changelog names the version.
3. **Stale `## Purpose` text.** A delta cannot edit a Purpose. `channel-adapter-contract`, `conversation-read-state`, `console-adapter`, `conversation-close` and `chat-signal-origination` name inbound or the read report in theirs. They need a hand edit at archive.

