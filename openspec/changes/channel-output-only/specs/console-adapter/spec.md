## ADDED Requirements

### Requirement: The console acts on conversations through commands, attributed to the person

The console SHALL close, reopen, delete, reset the context of and mark read or unread a conversation only through the conversation commands (`conversation-commands`), authenticated with the command credential. It SHALL send no such action through the channel contract or the signal contract.

Every command SHALL carry as `actor` the identity the console's forward-auth already attributes the write to. A write the console cannot attribute SHALL be refused by the console with 403 before any call is made.

The console SHALL hold the command credential only through its environment, projected by the kubelet. When the credential is absent the console SHALL show every write as unavailable with that reason, and SHALL still serve every read.

#### Scenario: A close is a command with an actor

- **WHEN** an operator closes a conversation from the console
- **THEN** the console calls the close command with the operator's forwarded identity as `actor`, and the manager records it

#### Scenario: An unattributable write is not sent

- **WHEN** a write request carries no forwarded identity
- **THEN** the console refuses it with 403 and the manager receives no command

#### Scenario: An unconfigured credential disables writes, not reads

- **WHEN** the console starts without the command credential
- **THEN** every command it would send is shown as unavailable with that reason, and the conversation views still render

#### Scenario: A read mark is a command

- **WHEN** the console marks a thread read or unread
- **THEN** it calls the read command naming the conversation and the `console` channel, with its opaque reader key

## MODIFIED Requirements

### Requirement: Console serves the channel adapter contract
The console SHALL be a conforming channel adapter and the declared receipt-only one: the manager deletes each op at the acknowledgement, with no delivery TTL and no report (`CHANNEL_RECEIPT_ADAPTERS`).

It SHALL read ops over the manager's stream `GET /channel/ops/stream?adapter=console` and acknowledge each with `POST /channel/ops/{id}/ack` on receipt, authenticating every call with its injected per-adapter derived token. It SHALL call no `/done`, since the manager consumes each op at the acknowledgement.

It SHALL tolerate an op offered more than once by rendering each op id once.

The console SHALL submit a person's typed message as a reply signal under `signal-adapter-contract`, never through the channel contract.

The reply SHALL carry the conversation's `correlationId` as `initiationId`, the `console` channel as its `agentops.dev/channel` label, the conversation's own `ID` as the `conversationId` field, and a `signalId` of its own for each message.

#### Scenario: Ensure-topic binds a console thread
- **WHEN** the console receives an `ensure-topic` op for a conversation
- **THEN** it uses the thread id the manager assigned (`console-<uid>`, derived from the conversation's UID), so the same conversation maps to the same thread across console restarts

#### Scenario: Re-offered op renders once
- **WHEN** a `send` op is offered twice (a failed acknowledgement, a reconnect)
- **THEN** the transcript shows the message exactly once, deduplicated by op id

#### Scenario: UI message enters through the shared router
- **WHEN** a user types a message in a joined conversation's transcript view
- **THEN** the console posts a chat signal to `/signal/inbound` carrying the conversation's `correlationId` and `conversationId`, and it is queued and acknowledged exactly as a reply from any other surface

#### Scenario: A conversation without a correlation id has no composer
- **WHEN** a joined conversation predates correlation ids
- **THEN** the composer is absent and the view states that a reply cannot be routed to it

#### Scenario: A reconnect is offered only unacknowledged ops
- **WHEN** the console's stream drops and it reconnects
- **THEN** it is pushed only the ops it never acknowledged, and none that it acknowledged

### Requirement: The console never re-ingests its own outbound posts
Messages the console receives as `send` ops (including relays of its own users' messages fanned back by the manager) SHALL never be posted back to `/signal/inbound` as a reply.

A UI-typed message SHALL be posted as a reply signal exactly once and rendered locally as pending until the corresponding ack or relay op confirms it.

The console adapter SHALL declare `echoesOwnMessages: false`, so the manager delivers a console user's own message back to the console and the pending message is confirmed.

#### Scenario: No relay loop through the console
- **WHEN** the manager fans a console user's own message back to the console thread as part of multi-channel relay
- **THEN** the console renders it (confirming the pending message) and does not re-submit it as a signal

### Requirement: The console holds a signal identity alongside its channel identity
The console SHALL serve both the channel adapter contract (carrying conversations) and the signal adapter contract (originating them and carrying replies), using two distinct derived tokens in one pod. Each token SHALL open only its own contract surface.

The channel identity SHALL be used for operations only, never to post input and never to originate. The signal identity SHALL carry every message a person types, new request and reply alike, and SHALL never be used to read operations.

The console's channel identity SHALL keep reading conversations through the state read surface, by the `stateAccess` declaration its `ChannelAdapter` already carries. This change adds no read and removes none.

#### Scenario: Identities do not substitute for one another
- **WHEN** the channel token is presented to `/signal/inbound`, or the signal token to `/channel/ops`
- **THEN** the request is rejected

#### Scenario: One workload, two contracts
- **WHEN** the console is running
- **THEN** a single pod long-polls or streams `/channel/ops` and posts to `/signal/inbound`, and no second workload exists for the signal role

#### Scenario: Reads keep their identity
- **WHEN** the console lists conversations
- **THEN** it reads them through the state read surface with the same identity as before this change
