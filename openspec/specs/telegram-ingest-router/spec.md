# telegram-ingest-router

## Purpose

Telegram serves exactly one update stream per bot token: a second concurrent
`getUpdates` returns `409`, and passing an offset destructively confirms
updates for every reader. Origination and continuation therefore cannot each
poll for themselves.

This capability covers:

- The three-component split: one router owning the poll loop and
  classifying each update locally by topic presence and forwarding every
  update to the signal adapter, and two adapters that never poll.
- The delegation of offset storage.
- The `ChannelAdapter` port parity that lets an adapter serve HTTP, which the router's offset calls reach.
- The chart bundle that ships it all.

## Requirements

### Requirement: One process reads a bot token's update stream
Exactly one component SHALL call `getUpdates` for a given bot token at any time. Telegram ingest SHALL be split into a router that owns the polling loop and a signal adapter that receives every update.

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

### Requirement: A channel adapter can serve a port

`ChannelAdapter` SHALL support `spec.port` with the same semantics
`SignalAdapter` already has: when set, the reconciler owns the Service and
injects the listen address into the workload. A channel adapter serves it for the router's offset calls and for nothing that carries a person's input.

#### Scenario: Reconciler owns the channel adapter Service

- **WHEN** a `ChannelAdapter` declares `spec.port`
- **THEN** the reconciler creates and owns the Service and injects the listen
  address, and the chart ships no Service for it

### Requirement: The chart delivers the whole stack as one bundle
The chart SHALL package Telegram as an embedded `telegram-bundle` subchart,
default off. Enabling it SHALL render the signal adapter and the channel adapter as adapter
CRs.

The router SHALL be rendered as a chart-owned `Deployment` — it produces no
signals and serves no CR, so it is not an adapter and SHALL NOT have a
`SignalAdapter` CR or any served CR of its own. It SHALL carry no
ServiceAccount token.

The bundle SHALL render the chat surface — the `Channel` and the chat
`SignalSource` — under an explicit `surface.enabled` flag, together with
the router, since without a bot token there is nothing to poll.

The chat `SignalSource` SHALL take the surface's own name by default, so
one name identifies the whole surface.

The bot credential SHALL be expressible two ways, exactly one at a time: a
reference to an existing Secret, or a supplied token from which the bundle
creates the Secret. Both forms SHALL be referenced by the sending `Channel` and
the polling router alike.

The bundle SHALL NOT render a `Pipeline`.

#### Scenario: Enabling renders implementations only
- **WHEN** `telegram-bundle.enabled=true` with `surface.enabled` false
- **THEN** the output contains the two adapter CRs and no Deployment or Service
  for them — the reconcilers create those — and no router, `Channel`,
  `SignalSource` or `Secret`

#### Scenario: An enabled surface renders its objects
- **WHEN** `surface.enabled=true` with a chat id and a credential
- **THEN** the output also contains the `Channel`, the chat `SignalSource` under
  the same name, the bot Secret, and the router Deployment — and no
  `SignalAdapter` for the router and still no `Pipeline`

#### Scenario: Disabled by default
- **WHEN** the chart renders with default values
- **THEN** no telegram resources are produced

#### Scenario: An incomplete surface is refused
- **WHEN** `surface.enabled=true` and the chat id is missing, or no credential
  is given, or both credential forms are given at once
- **THEN** the render fails naming exactly which value is wrong, instead of
  installing a surface that could never answer

#### Scenario: The bundle can own the Secret
- **WHEN** the credential is supplied as a token rather than a Secret reference
- **THEN** the bundle creates the Secret with key `botToken`, and the Channel and
  the router Deployment both reference it by name

#### Scenario: The unclaimed sources are announced
- **WHEN** the surface renders
- **THEN** the post-install notes state that nothing answers yet and print the
  wiring to declare, pre-filled with the rendered source and channel names

#### Scenario: The router carries no Kubernetes identity
- **WHEN** the router workload renders
- **THEN** it disables ServiceAccount token automounting and no Role,
  RoleBinding or adapter token is created for it

### Requirement: Offset persistence is delegated downstream
The router SHALL own the in-flight offset value but SHALL NOT own its
storage. It SHALL obtain the offset at startup and report each confirmed
offset downstream, where the channel adapter persists it through the
existing adapter state API.

Because storage never moves, replacing the router workload SHALL NOT lose
the cursor.

#### Scenario: Restart resumes from the persisted offset
- **WHEN** the router restarts
- **THEN** it resumes from the persisted offset rather than re-reading the full
  backlog

#### Scenario: A replayed batch is harmless
- **WHEN** the router crashes before an offset is persisted and replays a batch
- **THEN** each replayed update yields the same `initiationId` as its first delivery, so routing converges instead of duplicating conversations

#### Scenario: Re-modelling the router keeps the cursor
- **WHEN** the router moves from an adapter CR to a chart-owned Deployment
- **THEN** the new workload resumes from the same persisted offset, because the
  offset lives in the channel adapter and was never the router's to hold

### Requirement: The router's Bot API endpoint is configuration

The router SHALL resolve the Bot API base URL from the environment
variable `TELEGRAM_API_BASE`, defaulting to `https://api.telegram.org`
when unset, and SHALL use it for its `getUpdates` poll loop AND for every
call it relays for the channel adapter.

The chart that owns the router's Deployment SHALL inject it alongside
the existing forwarding targets and bot token, rendering no entry when
unset.

This value SHALL never be settable on the channel adapter
(`telegram-channel-adapter`'s own requirement for this capability is
REMOVED): the router is the only Bot API caller left, so it is the only
process with a base URL to configure.

An absent `TELEGRAM_API_BASE` is a normal configuration and SHALL take
the default without comment, unlike the forwarding targets and the bot
token, whose absence exits the process at startup.

#### Scenario: Default installs are unchanged
- **WHEN** the router runs with `TELEGRAM_API_BASE` unset
- **THEN** it polls and relays to `https://api.telegram.org` and starts normally, since the value is optional rather than required

#### Scenario: The poll loop honours the override
- **WHEN** `TELEGRAM_API_BASE` is set to a local endpoint
- **THEN** `getUpdates` and every relayed call are issued against that endpoint, and the router's classification and verbatim forwarding are unchanged

#### Scenario: Redirecting the endpoint does not create a second consumer
- **WHEN** the router is pointed at a local endpoint for testing
- **THEN** there is still exactly one `getUpdates` consumer per deployment, and the single-consumer invariant is unaffected by where it points

### Requirement: The router relays outbound Bot API calls for the channel adapter

The router SHALL serve `POST /telegram/call/{method}`, relaying the
request body and its `Content-Type` to the real Bot API verbatim, and
relaying the Bot API's own response — status and body — back verbatim.

This is the outbound half of the router holding the bot credential alone
(chat-ops-broker-telegram-gateway). The channel adapter composes a Bot
API call exactly as before. It issues the call to this endpoint instead
of to `api.telegram.org` directly, and holds no copy of the token.

The router SHALL listen for the endpoint on the port set by the chart
value `router.callPort` (default `8080`), and the chart's NetworkPolicy
SHALL admit the channel adapter on that port.

The endpoint SHALL require the gateway token, a bearer token distinct
from the router's inbound push to the channel adapter's `POST /updates`,
which carries no bearer token.

It is the `gatewayToken` the channel adapter sends (Requirement: Adapter
owns its gateway binding and config parsing).

The router SHALL read it from `TELEGRAM_CALL_TOKEN`. The chart projects
that from the `gatewayToken` key of the credential Secret, generated
once at install. An unset `TELEGRAM_CALL_TOKEN` SHALL exit the process at
startup, naming it, the same as the forwarding targets and the bot
token.

The channel adapter's existing inbound endpoint (`POST /updates` in
`channels/telegram/main.go`, the router's push target, unchanged by this
change) can only inject a fabricated inbound message, which the adapter
still filters before acting on it — network-level trust is enough there.

This endpoint can SEND, with the live bot credential, any Bot API method
at all. A caller must additionally prove it was handed the token.

#### Scenario: A JSON method call is relayed
- **WHEN** the channel adapter posts a `sendMessage`-shaped JSON body to `/telegram/call/sendMessage` with a valid bearer token
- **THEN** the router forwards it to the real Bot API and relays the response verbatim

#### Scenario: A multipart upload is relayed
- **WHEN** the channel adapter posts a `sendDocument` multipart body
- **THEN** the router forwards the body and its `Content-Type` unchanged, with no knowledge of the encoding

#### Scenario: A Telegram-side error is relayed, not absorbed
- **WHEN** the real Bot API answers `ok:false`, with or without `parameters.retry_after`
- **THEN** the router relays that response verbatim, and the channel adapter's own retry logic reads it exactly as it would a direct response

#### Scenario: A missing or wrong token is refused
- **WHEN** a call to `/telegram/call/{method}` carries no bearer token, or the wrong one
- **THEN** the router refuses it with 401 before making any call to the real Bot API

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
