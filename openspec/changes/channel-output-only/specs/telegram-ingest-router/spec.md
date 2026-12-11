## ADDED Requirements

### Requirement: A reply in a topic is carried by the signal adapter

A person's message inside a forum topic SHALL reach the manager as a chat signal posted by the Telegram signal adapter, and the channel adapter SHALL post nothing for it.

For such a message, from a sender the source's approvers allow, in the chat the source names, the signal adapter SHALL:

1. look the topic up through the signal contract's thread lookup, which answers both ids, with the `Channel` its source names and the topic id as the thread id
2. post a `chat` signal whose `initiationId` is the `correlationId` it received, whose `conversationId` field is the `conversationId` it received, whose `agentops.dev/channel` label is that `Channel` and whose `signalId` is the update's own id, scoped to the source
3. post nothing when the lookup says the topic is unknown, and say nothing to the person

A tap on a control inside a topic SHALL take the same path, carrying the command the control stands for as the signal's text.

#### Scenario: A reply in a topic reaches its conversation

- **WHEN** an approved person writes in the topic of an open conversation
- **THEN** a chat signal carrying that conversation's `correlationId` and `conversationId` is posted by the signal adapter and the text is appended to the conversation as an input

#### Scenario: Two replies are two messages

- **WHEN** a person writes twice in one topic
- **THEN** two signals carry the same `initiationId` and conversation id and different `signalId`s, and both are delivered

#### Scenario: A re-delivered update is one message

- **WHEN** the router replays an update after a crash
- **THEN** the signal adapter posts the same `signalId` and one `Signal` exists

#### Scenario: A message in an unknown topic is dropped

- **WHEN** a person writes in a topic no conversation holds
- **THEN** the lookup answers 404, nothing is posted and no conversation is adopted

#### Scenario: An unapproved sender is dropped before any lookup

- **WHEN** a person not in the source's approvers writes in a topic
- **THEN** the signal adapter drops the update and makes no request to the manager

#### Scenario: A reply in a closed conversation gets a notice

- **WHEN** a person writes in the topic of a closed conversation
- **THEN** the signal is dropped by the manager as `conversation_closed` and the topic receives the notice that the conversation is closed and can be reopened

## MODIFIED Requirements

### Requirement: One process reads a bot token's update stream
Exactly one component SHALL call `getUpdates` for a given bot token at any time. Telegram ingest SHALL be split into a router that owns the polling loop and a receiving signal adapter.

Neither the router nor the channel adapter polls, and the channel adapter receives no update.

The router SHALL forward every message and every control selection verbatim to the signal adapter, whether or not it carries a topic id.

The signal adapter SHALL decide, by topic presence, whether an update is a new request on the general surface or a reply in a topic. The router SHALL make no such decision and SHALL need no manager round-trip.

The router is also the SOLE holder of the bot credential, inbound and outbound alike (chat-ops-broker-telegram-gateway). Its `POST /telegram/call/{method}` endpoint relays every outbound Bot API call on the channel adapter's behalf. The channel adapter never holds a copy of the token to send with.

A selection on a message's controls SHALL be acknowledged to Telegram immediately by the router. The acknowledgement is unconditional, carries no content, and requires no configuration. It is stream hygiene like the offset, and the router is the one component that always holds the token.

Acknowledging it downstream would require giving a credential to a component that deliberately holds none.

The single-consumer rule SHALL be enforced STRUCTURALLY: one router workload per bot token, single-instance with a recreate rollout, rather than by one process multiplexing several tokens. A router SHALL serve exactly one token.

#### Scenario: Only the router polls
- **WHEN** the telegram stack is running
- **THEN** exactly one `getUpdates` loop exists per distinct bot token, in the router, and neither adapter polls

#### Scenario: General-surface message is an origination
- **WHEN** an update arrives with no topic id
- **THEN** the router forwards it to the signal adapter, which normalizes it and posts `/signal/inbound` with a fresh `initiationId`

#### Scenario: Topic message is a continuation
- **WHEN** an update arrives with a topic id
- **THEN** the router forwards it to the signal adapter, never to the channel adapter, and the signal adapter posts it as a reply

#### Scenario: A selection is classified by the same rule
- **WHEN** a person selects a control on a message in a topic or on the general surface
- **THEN** the router forwards it to the signal adapter, which treats it as a message by the same topic-presence rule

#### Scenario: A selection is acknowledged at once
- **WHEN** a selection arrives
- **THEN** the router acknowledges it to Telegram before forwarding, so the person's client does not wait on the downstream result

#### Scenario: The signal adapter still holds no credential
- **WHEN** a selection is handled end to end
- **THEN** the signal adapter contacts Telegram at no point, and holds no bot token

#### Scenario: A rollout never overlaps two pollers
- **WHEN** the router workload is updated
- **THEN** the old instance is stopped before the new one starts

#### Scenario: Migration never double-polls
- **WHEN** an install migrates from an adapter-modelled router to the chart-owned workload following the documented steps
- **THEN** at no point do two consumers of one bot token run simultaneously

### Requirement: The router holds no channel configuration
The router SHALL forward updates verbatim and SHALL NOT read `Channel`
configuration. Chat-id matching and approver filtering SHALL live in the signal adapter, against its own source listing.

The router SHALL NOT read any CR, and SHALL NOT contact the manager at all.

Its forwarding target and bot token SHALL arrive as environment, injected
by the chart that renders the adapters. That chart already
knows the Service name, so fetching it back through an authenticated
contract taught it nothing it did not render itself.

The router therefore holds no adapter token and is outside the adapter
trust domain.

Missing configuration SHALL fail startup with a message naming what is absent,
rather than leaving the process idle.

#### Scenario: Non-approved sender is filtered downstream
- **WHEN** an update arrives from a sender not in the served source's approvers
- **THEN** the signal adapter drops it silently, and the router is unaware of the policy

#### Scenario: Router reads no channel policy
- **WHEN** the router runs
- **THEN** it reads no `Channel` configuration and no chat id or approver list from the manager, and forwards every update without contacting it

#### Scenario: Router reads nothing from the manager
- **WHEN** the router runs
- **THEN** it makes no request to the manager, holds no adapter token, and forwards every update from the update alone

#### Scenario: Updates are forwarded byte for byte
- **WHEN** the router forwards an update
- **THEN** the signal adapter gets the Telegram update verbatim, so no field is lost to re-encoding on the way through

#### Scenario: Misconfiguration is loud
- **WHEN** the forwarding target or the bot token is absent from the environment
- **THEN** the process exits naming the missing values, so the pod crash-loops with the reason visible rather than running and doing nothing
