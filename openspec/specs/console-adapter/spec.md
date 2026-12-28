# console-adapter Specification

## Purpose

The console backend's half of the CHANNEL contract. It is a conforming channel adapter, streaming `/channel/ops/stream?adapter=console` and acknowledging ops.

What a person types travels the signal lane instead, a chat signal to `POST /signal/inbound`. The backend is both the channel adapter and the signal adapter, and the browser reaches the cluster through the same two contracts Telegram does and through no other path.

Its thread ids are DERIVED from the conversation's UID, so a restart re-resolves every binding with nothing stored. Its transcript is a CACHE of `status.runs[]`, never the only copy of what was said.

## Requirements

### Requirement: Console serves the channel adapter contract
The console SHALL be a conforming channel adapter and the declared receipt-only one: the manager deletes each op at the acknowledgement, with no delivery TTL and no report (`CHANNEL_RECEIPT_ADAPTERS`).

The console's channel adapter SHALL be the console channel adapter component of the console backend container. The console backend is the workload of the console's `ChannelAdapter`, and no other container serves that contract.

The component hands each op it receives to the `conversations` module's backend component through that module's `contract` package (`console-modules`).

It SHALL read ops over the manager's stream `GET /channel/ops/stream?adapter=console` and acknowledge each with `POST /channel/ops/{id}/ack` on receipt, authenticating every call with its injected per-adapter derived token. It SHALL call no `/done`, since the manager consumes each op at the acknowledgement.

It SHALL tolerate an op offered more than once by rendering each op id once.

The channel side SHALL make no business write to the manager, only the acknowledgement above. The console signal adapter component SHALL submit a person's typed message as a reply signal under `signal-adapter-contract`, never through the channel contract.

The `conversations` module SHALL hand the message to that component through its `contract` package and SHALL NOT post to the manager itself.

The reply SHALL carry the conversation's `correlationId` as `initiationId`, the `console` channel as its `agentops.dev/channel` label, the conversation's own `ID` as the `conversationId` field, and a `signalId` of its own for each message.

#### Scenario: Ensure-topic binds a console thread
- **WHEN** the console backend receives an `ensure-topic` op for a conversation
- **THEN** it uses the thread id the manager assigned (`console-<uid>`, derived from the conversation's UID), so the same conversation maps to the same thread across restarts

#### Scenario: Re-offered op renders once
- **WHEN** a `send` op is offered twice (a failed acknowledgement, a reconnect)
- **THEN** the transcript shows the message exactly once, deduplicated by op id

#### Scenario: UI message enters through the shared router
- **WHEN** a user types a message in a joined conversation's transcript view
- **THEN** the console backend posts a chat signal to `/signal/inbound` carrying the conversation's `correlationId` and `conversationId`, and it is queued and acknowledged exactly as a reply from any other surface

#### Scenario: A conversation without a correlation id has no composer
- **WHEN** a joined conversation predates correlation ids
- **THEN** the composer is absent and the view states that a reply cannot be routed to it

#### Scenario: A reconnect is offered only unacknowledged ops
- **WHEN** the console backend's stream drops and it reconnects
- **THEN** it is pushed only the ops it never acknowledged, and none that it acknowledged

#### Scenario: Notices arrive at the console backend directly
- **WHEN** the manager sends a busy acknowledgement, a farewell, a closed-thread notice or a notice naming no thread to the console channel
- **THEN** the console backend receives it as an op and renders it, and no other console container is involved

### Requirement: The console acts on conversations through commands, attributed to the person
The console SHALL close, reopen, delete, reset the context of and mark read or unread a conversation only through the conversation commands (`conversation-commands`), authenticated with the command credential. It SHALL send no such action through the channel contract or the signal contract.

Every command SHALL carry as `actor` the identity the console's forward-auth already attributes the write to. A write the console cannot attribute SHALL be refused by the console backend with 403 before any call is made.

The console backend SHALL hold the command credential only through its environment, projected by the kubelet from the Secret the console `Channel` names in `credentialsSecretRef`, as the key `commandToken`. The frontend SHALL NOT hold it.

When the credential is absent the console backend SHALL show every write as unavailable with that reason, and SHALL still serve every read.

#### Scenario: A close is a command with an actor
- **WHEN** an operator closes a conversation from the console
- **THEN** the console backend calls the close command with the operator's forwarded identity as `actor`, and the manager records it

#### Scenario: An unattributable write is not sent
- **WHEN** a write request carries no forwarded identity
- **THEN** the console backend refuses it with 403 and the manager receives no command

#### Scenario: An unconfigured credential disables writes, not reads
- **WHEN** the console backend starts without the command credential
- **THEN** every command it would send is shown as unavailable with that reason, and the conversation views still render

#### Scenario: A read mark is a command
- **WHEN** the console marks a thread read or unread
- **THEN** the console backend calls the read command naming the conversation and the `console` channel, with its opaque reader key

#### Scenario: Only the console backend holds the credential
- **WHEN** the frontend's environment and mounts are inspected
- **THEN** it holds no command credential

### Requirement: Fan-out traffic renders as a live transcript
`send` ops received by the console backend (agent results, acks, attributed relays, and the console backend's own users' messages delivered back) SHALL append to a bounded in-memory per-thread transcript streamed to connected browsers in real time. Relayed messages SHALL be rendered as attributed remote-user messages, visually distinct from agent output and from messages typed in the console itself.

The transcript SHALL be a CACHE of the conversation's durable message record, never its only copy. Every read SHALL merge the live buffer with that record, so a thread shows its full history whether or not the buffer still holds it — including the message that STARTED the conversation.

The console backend SHALL NOT reconstruct the record by watching the input queue, and SHALL NOT recover a message's text or its sender by matching text it posted earlier. Both were workarounds for messages that had no durable home and never arrived by the channel path, and they SHALL be removed rather than kept as a fallback.

A message SHALL be rendered ONCE however many paths carry it. A message typed in this console and delivered back by the manager is the same message, not two.

The speaker SHALL be named for a reader: a message SHALL be attributed to its sender when one is known, and otherwise to a word describing who spoke. Internal message-kind identifiers SHALL NOT be shown as a speaker's name.

#### Scenario: A relay from another bound channel is attributed
- **WHEN** a conversation is bound to both a telegram channel and the console, and a user replies in Telegram
- **THEN** the console transcript shows the relayed message attributed to its Telegram sender, not as agent output

#### Scenario: A conversation started from the console reads from its first message
- **WHEN** a person starts a conversation from the console composer and the agent answers
- **THEN** the transcript shows the question then the answer, in that order

#### Scenario: A message typed here appears once
- **WHEN** a person types a reply and the manager delivers that same message back to this console
- **THEN** the transcript shows one message, confirmed rather than duplicated

#### Scenario: Transcript is ephemeral, runs are durable
- **WHEN** the console restarts and a browser reconnects to a conversation
- **THEN** the view is rebuilt from the conversation's durable message record — every message, not only the answers — with the live transcript resuming from the restart point

### Requirement: The console never re-ingests its own outbound posts
Messages the console receives as `send` ops (including relays of its own users' messages fanned back by the manager) SHALL never be posted back to `/signal/inbound` as a reply.

A UI-typed message SHALL be posted as a reply signal exactly once and rendered locally as pending until the corresponding ack or relay op confirms it.

The console adapter SHALL declare `echoesOwnMessages: false`, so the manager delivers a console user's own message back to the console and the pending message is confirmed.

#### Scenario: No relay loop through the console
- **WHEN** the manager fans a console user's own message back to the console thread as part of multi-channel relay
- **THEN** the console renders it (confirming the pending message) and does not re-submit it as a signal

### Requirement: Observed vs joined conversations
A conversation SHALL be **joined** when the console Channel holds a thread binding in `status.threads[]`, and **observed** otherwise. Observed conversations SHALL be fully visible — phase, runs, results, graph, sequence — but SHALL carry no composer, because there is no thread to post into.

Conversations the console **originated** SHALL arrive joined without any Pipeline edit: the router appends the originating channel, so a console-started conversation already holds a console thread. Joining a Pipeline SHALL therefore be required only to observe and reply to conversations that other signal sources started.

Where a conversation is observed and not joined, the UI SHALL state why and print the exact patch that would add the console Channel to that Pipeline's `channelRefs[]`. Neither the chart nor the console SHALL make that edit.

#### Scenario: Unjoined pipeline is watchable but not writable
- **WHEN** a Conversation belongs to a Pipeline whose channels do not include the console channel
- **THEN** the console shows its phase, runs, and results from CR status but offers no message input

#### Scenario: Self-started conversations are immediately replyable
- **WHEN** a user starts a conversation from the console against a pipeline that does not list the console channel
- **THEN** the conversation holds a console thread and its composer is live, with no Pipeline edit

#### Scenario: Another source's work is visible but read-only
- **WHEN** a conversation started by a cluster-event source belongs to a pipeline that does not list the console channel
- **THEN** it is fully visible, has no composer, and the UI shows the reason and the joining patch

#### Scenario: The console makes no wiring edits
- **WHEN** any unjoined pipeline is displayed
- **THEN** the console has written nothing to the Pipeline, and only prints the patch

### Requirement: The console holds a signal identity alongside its channel identity
The console SHALL serve both the channel adapter contract (carrying conversations) and the signal adapter contract (originating them and carrying replies), using two distinct derived tokens in one pod. Each token SHALL open only its own contract surface.

One workload SHALL serve both identities. The console's `ChannelAdapter` owns the console backend's Deployment and injects both tokens. The console's `SignalAdapter` is externally served by it (`servedBy`) and owns no workload.

The channel identity SHALL be used for operations and the state read only, never to post input and never to originate. The signal identity SHALL carry every message a person types, new request and reply alike, and SHALL never be used to read operations.

The console's channel identity SHALL keep reading conversations and signals through the state read surface, by the `stateAccess` declaration its `ChannelAdapter` already carries. Reading signals rides that same token, which already opens the whole state surface, so no new grant is added and none is removed.

The frontend SHALL hold neither identity.

#### Scenario: Identities do not substitute for one another
- **WHEN** the channel token is presented to `/signal/inbound`, or the signal token to `/channel/ops`
- **THEN** the request is rejected

#### Scenario: One workload, two contracts
- **WHEN** the console is running
- **THEN** a single console backend pod streams `/channel/ops` and posts to `/signal/inbound`, no second workload exists for the signal role, and the frontend pod holds neither token

#### Scenario: Reads keep their identity
- **WHEN** the console lists conversations
- **THEN** the console backend reads them through the state read surface with the same identity as before this change

### Requirement: The signal card draws severity when present

The transcript's signal card SHALL draw the `signal` message's `severity`
field where present, tinted from the theme's existing status tokens.

| Severity | Token |
|---|---|
| `critical` | `--ao-danger` |
| `error` | `--ao-danger` |
| `warning` | `--ao-warning` |
| `info` | `--ao-neutral` |

No new theme token SHALL be added for this. A card whose message carries
no `severity` SHALL render exactly as it does today.

#### Scenario: A critical signal is tinted

- **WHEN** a `signal` message carries `severity: critical`
- **THEN** the card draws the severity tinted with `--ao-danger`

#### Scenario: A warning signal is tinted

- **WHEN** a `signal` message carries `severity: warning`
- **THEN** the card draws the severity tinted with `--ao-warning`

#### Scenario: An unrated signal is unchanged

- **WHEN** a `signal` message carries no `severity`
- **THEN** the card renders exactly as it did before this requirement
  existed

### Requirement: The console backend passes both adapter conformance sets

The console backend SHALL comply with the channel adapter contract in its console channel adapter component and with the signal adapter contract in its console signal adapter component.

The repository's black-box adapter conformance suite (`contract-conformance-suite`) SHALL verify both by running the built console backend binary against its fake manager.

The console backend binary SHALL be listed in the suite's implementations under test and SHALL pass the channel adapter conformance set and the signal adapter conformance set.

One process plays both roles, so these obligations SHALL hold across them.

| Obligation | Meaning for one process in both roles |
|---|---|
| `ADA-5` | the console backend never re-ingests its own outbound op as a signal |
| `ADA-14`, `ADP-2` | a correlation id is propagated verbatim from the conversation record, and the channel side never creates, derives or alters one |
| `ADP-3` | the signal side applies no dedup, cooldown or grouping |
| Receipt-only acknowledgement | the channel side acknowledges each op on receipt, calls no `/done`, and the manager deletes the op |

```text
channel side  -- op received --> conversations module (contract) --> transcript
signal side   <-- typed input -- conversations module (contract)
no edge between the two adapter components, and no op ever becomes a signal
```

#### Scenario: The binary is listed and passes both sets

- **WHEN** the conformance suite runs
- **THEN** the console backend binary runs against the fake manager and passes the channel set and the signal set

#### Scenario: An outbound op is never re-ingested

- **WHEN** the console backend receives a `send` op and renders it
- **THEN** the fake manager receives no signal derived from that op

#### Scenario: Correlation ids are not derived by the channel side

- **WHEN** the console backend posts a reply signal for a conversation
- **THEN** the `initiationId` equals the `correlationId` on the conversation record, verbatim, and the channel side has created or altered none

#### Scenario: The signal side applies no dedup

- **WHEN** a person sends two identical messages in a conversation
- **THEN** the console backend posts two signals, each with its own `signalId`, and drops neither
