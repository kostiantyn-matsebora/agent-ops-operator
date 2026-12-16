## ADDED Requirements

### Requirement: A channel is output only

A channel adapter SHALL carry a conversation onto a surface and SHALL NOT carry input from it. The channel contract SHALL consist of what an adapter owes its own operation:

- reading, acknowledging and reporting outbound operations, and the receipt-only push stream
- listing the channels it serves
- persisting its own cursor state
- reporting a channel's readiness
- reading the command vocabulary

No `/channel/*` route SHALL accept a person's message, act on a conversation or record a read mark. A person's input reaches the manager as a signal, and an action on a conversation is a conversation command.

An adapter that consumes only these routes SHALL be fully conformant.

#### Scenario: An output-only adapter is conformant

- **WHEN** an adapter reads, acknowledges and reports operations and never calls any other route
- **THEN** it is fully conformant and serves its channels completely

#### Scenario: The channel token opens no input

- **WHEN** an adapter holding a channel token looks for a route that accepts a person's message
- **THEN** none exists under `/channel/*`

#### Scenario: The channel token does not open the command surface

- **WHEN** a derived or master adapter token is presented on `/command/*`
- **THEN** the manager responds 401

### Requirement: A retired route answers 410 naming its replacement

For one manager release after this contract moves to its fourth major version, each retired route SHALL answer an authenticated request with `410 Gone`. The body SHALL be a JSON object carrying `error` and `replacement`, and the route SHALL perform nothing.

| Retired route | Replacement named |
|---|---|
| `POST /channel/inbound` | `POST /signal/inbound` carrying a `chat` signal |
| `POST /channel/conversations/{name}/reopen` | `POST /command/conversations/{name}/reopen` |
| `POST /channel/conversations/{name}/delete` | `POST /command/conversations/{name}/delete` |
| `POST /channel/conversations/{name}/reset-context` | `POST /command/conversations/{name}/reset-context` |
| `POST /channel/read` | `POST /command/conversations/read` |

An unauthenticated request SHALL still receive 401, so the answer reveals nothing to a caller with no credential. After that release the routes SHALL answer 404 as any unknown route does.

```
POST /channel/inbound
410
{"error": "retired in channel contract 4.0.0: a reply is a chat signal",
 "replacement": "POST /signal/inbound with kind chat"}
```

#### Scenario: A retired route says where to go

- **WHEN** an authenticated adapter posts to `/channel/inbound` during the release that serves the notice
- **THEN** the manager responds 410 with `replacement` naming the signal route, and nothing is routed

#### Scenario: An unauthenticated caller learns nothing

- **WHEN** a request with no valid token reaches a retired route
- **THEN** the manager responds 401

#### Scenario: The notice ends

- **WHEN** the release that served the notice has passed
- **THEN** the retired routes answer 404

### Requirement: The wire contract value is 4, and 3 is served for one release

The wire `contract` value an adapter declares on the outbound long-poll SHALL move from `3` to `4` with the document's fourth major version. The shape of every operation is unchanged.

For one manager release the manager SHALL accept `3` as well as `4` and serve operations identically. A `3` is a declaration that the adapter may still call a retired route, which then answers 410.

After that release a `3` SHALL be refused with the existing `400` naming the version to build against.

An absent or unknown value SHALL be refused with `400` naming the accepted values.

#### Scenario: A current adapter declares 4

- **WHEN** an adapter declaring `contract` `4` polls for operations
- **THEN** it is served

#### Scenario: A previous adapter is served for one release

- **WHEN** an adapter declaring `contract` `3` polls during the release that accepts it
- **THEN** it is served the same operations, and a call to a retired route answers 410

#### Scenario: A previous adapter is refused after the grace

- **WHEN** an adapter declaring `contract` `3` polls after that release
- **THEN** the manager refuses it with `400` naming `4` as the version to build against

## MODIFIED Requirements

### Requirement: A channel adapter never mints a correlation id

A channel adapter SHALL NOT create, derive or alter any correlation id. It sits downstream of signal processing: the manager-issued `correlationId` reaches it with the binding and its operations.

The adapter's only id work is transport translation: `correlationId` on one side, the transport's thread id on the other. A channel adapter holds no input role, so it never posts a reply.

The component that carries a person's reply on a surface is a signal adapter, and it propagates the `correlationId` verbatim under `signal-adapter-contract`.

Origination and reply both travel the signal lane. No `/channel/*` route accepts a new conversation or a reply.

#### Scenario: A reply carries the id it was given

- **WHEN** a person replies in a bound thread and the signal adapter fronting that surface posts the reply
- **THEN** the signal is correlated by the `correlationId` the manager issued for that binding, which the operations carried, and no channel adapter has created an id of its own

#### Scenario: No origination through the channel contract

- **WHEN** a channel adapter wants a new conversation started
- **THEN** no `/channel/*` route accepts one, and origination travels the signal lane, where the originating surface supplies the `initiationId`

#### Scenario: No reply through the channel contract

- **WHEN** a person replies in a bound thread
- **THEN** the channel adapter posts nothing for it, and the reply is a chat signal under `signal-adapter-contract`

### Requirement: Every outbound operation carries the conversation's identity

Each operation delivered on `/channel/ops` SHALL additionally carry `conversationId`, the conversation's system identity (`conversation-identity`), beside the display name in `conversation` and the `correlationId`. The value is OPAQUE to the adapter.

It is carried, compared for equality, never parsed, and never shown to a person as a name.

`conversationId` is the field an adapter keys its own per-conversation state on. `conversation` stays what a person reads. A name can be reused by a later conversation and `conversationId` never is, so state keyed on the name can be inherited by a stranger.

The field travels with the `contract` `3` bump. An adapter that does not use it SHALL remain fully conformant, ignoring it as it ignores any field it does not know.

The three names are distinct and SHALL NOT be conflated:

| Field | Is |
|---|---|
| `conversation` | the display name, reusable, what a person types |
| `conversationId` | the system identity, unique for one life of a conversation |
| `correlationId` | the signal's adopted `initiationId`, shared by many conversations |

#### Scenario: An op carries all three

- **WHEN** an adapter receives an operation for a signal-originated conversation named `alert-node-down-ns-2`
- **THEN** the operation carries `conversation` as `alert-node-down-ns-2`, `conversationId` as the identity minted for that life of the name, and `correlationId` as the adopted `initiationId`

#### Scenario: A reused name is told apart

- **WHEN** a conversation is deleted, a new one is created under the same name, and an adapter still holds state keyed on the first one's `conversationId`
- **THEN** operations for the new conversation carry a different `conversationId`, and the adapter's state for the first is not applied to it

#### Scenario: An adapter at the current contract may ignore the field

- **WHEN** an adapter declaring `contract` `4` never reads `conversationId`
- **THEN** it receives and completes operations as any conformant adapter does

### Requirement: Adapters need no Kubernetes access

The contract SHALL carry everything an adapter needs beyond ops: `GET /channel/channels?adapter=<t>` returns the channels of that type with their opaque `spec.config` and a `credentialEnvPrefix` locating each channel's projected credentials in the adapter's own environment (Secret key `K` is env `<prefix>K`).

`GET/PUT /channel/state/{channel}/{key}` persists adapter cursor state (manager-side, as Channel annotations) across adapter restarts. `POST /channel/channels/{name}/status` sets the Channel's Ready condition, where adapters report their own config validation results.

The prefix SHALL be derived from projection metadata (the Channel name), never from Secret values or key enumeration.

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

## REMOVED Requirements

### Requirement: Inbound messages enter through the shared router

**Reason**: A channel is output only. A person's reply is a signal, so two lanes for one meaning collapse into one. `chat-signal-origination` states the reply lane and `multi-channel-conversations` states the delivery of a reply to the other bound channels.

**Migration**: An adapter posts the reply to `POST /signal/inbound` as a `chat` signal whose `initiationId` is the thread's `correlationId` and whose `conversationId` field is its `conversationId`, under `signal-adapter-contract`. A request to the retired route answers 410 for one release.

### Requirement: Manager verbs let a bound surface act on a conversation it carries

**Reason**: Acting on a conversation is a manager operation, not channel traffic. The binding no longer bounds reach, because the caller is an operator application and not a channel.

**Migration**: Reopen, delete and reset-context are commands under `conversation-commands`, on a dedicated credential that every call pairs with an actor. A request to the retired routes answers 410 for one release.

### Requirement: An adapter MAY report a thread read

**Reason**: Read marks belong to the application that renders unreadness, and that application is not a channel adapter. The rules are unchanged and move with the verb.

**Migration**: Mark read and mark unread are the read command of `conversation-commands`, keyed by conversation and channel instead of by thread id. `conversation-read-state` keeps the watermark semantics.

### Requirement: A read report is a bounded batch with per-thread outcomes

**Reason**: The batch rules move with the read command, which keeps the 50-entry bound and the per-entry outcomes.

**Migration**: Use the read command of `conversation-commands`. The outcomes `marked`, `skipped` and `failed` and the totals are unchanged.
