## ADDED Requirements

### Requirement: The channel adapter carries output only

The Telegram channel adapter SHALL consume `/channel/ops`, acknowledge and report each operation, serve its own cursor state and report its channels' readiness. It SHALL post no message, no read mark and no command to the manager, and it SHALL receive no update from the router.

The router's offset SHALL stay persisted through the channel adapter's cursor state, which is its own operation.

#### Scenario: A topic message makes the channel adapter do nothing

- **WHEN** a person writes in a topic
- **THEN** the channel adapter issues no request to the manager, and the reply travels as a signal under `telegram-ingest-router`

#### Scenario: The offset survives the change

- **WHEN** the router restarts after this change
- **THEN** it resumes from the offset the channel adapter persisted

## MODIFIED Requirements

### Requirement: Telegram runs as an external reference adapter, not in the manager

The manager SHALL contain no Telegram-specific code: no poller, no Bot
API client, no bot-token reads. It SHALL also contain no
Telegram-specific presentation — HTML composition, entity escaping, the
4096-character message limit, and forum-topic naming limits SHALL live
in the adapter alone.

A reference adapter in `channels/telegram/` (own binary and image,
precedent `runtimes/claude/`) SHALL serve Channels whose `spec.adapter`
names its `ChannelAdapter` CR.

It SHALL consume the channel adapter contract: offset persistence on
behalf of the router, topic creation via `createForumTopic`, and message sends with HTML parse mode
and general-topic fallback. Approver filtering by Telegram user id belongs to the signal adapter, which carries a person's input.

The adapter SHALL hold NO Telegram credential of its own
(chat-ops-broker-telegram-gateway). Every Bot API call it composes
SHALL be issued to the telegram-ingest-router's `POST
/telegram/call/{method}` endpoint, never directly to the Bot API. The
router is the sole holder of the bot token, both directions.

The call SHALL carry `gatewayToken` as a bearer header, the same token
the router's own endpoint requires.

The adapter SHALL render each typed outbound message for Telegram:
composing HTML from markdown bodies, escaping payload content so
markup-bearing text cannot break parsing, splitting or truncating
oversized messages, and deriving forum-topic names from the
`ensure-topic` descriptor within Telegram's own naming limit.

It MAY present an oversized `signal` payload as a document rather than
text.

Routing-visible behavior (commands, adoption, busy-acks) SHALL be
whatever the manager implements. The adapter adds no routing
rules of its own, so a command naming a Pipeline reaches Telegram users
through exactly the same path as any other surface.

#### Scenario: End-to-end Telegram flow through the adapter
- **WHEN** a Telegram user sends `/pipelines` to a bot whose signal adapter serves a source naming a Channel the adapter serves
- **THEN** the listing of addressable Pipelines arrives in Telegram, produced by the manager as a `notice` message and rendered by the channel adapter

#### Scenario: Manager has no Telegram surface
- **WHEN** the manager runs with no Telegram adapter deployed
- **THEN** it performs no Telegram API calls and no bot-token secret reads, and non-Telegram channels work normally

#### Scenario: Approver filtering stays enforced
- **WHEN** a Telegram update arrives from a user id not in the source's configured approvers
- **THEN** the signal adapter drops it without posting a signal and the channel adapter is never involved

#### Scenario: Oversized message is split, not failed
- **WHEN** a message renders longer than Telegram's per-message limit
- **THEN** the adapter splits it into consecutive messages at Telegram's limit, truncating only a single unsplittable run, and the operation completes successfully

#### Scenario: Markup in a payload does not break the post
- **WHEN** a signal payload contains `<`, `>`, or `&`
- **THEN** the adapter escapes it and the message posts with the content intact

#### Scenario: Topic name comes from the descriptor
- **WHEN** an `ensure-topic` descriptor would render a name longer than Telegram allows
- **THEN** the adapter shortens it and creates the topic

### Requirement: Single getUpdates consumer preserved
Exactly one getUpdates consumer per **bot token** SHALL hold at all times. The polling loop SHALL live in the telegram ROUTER component, not in the channel adapter.

The router SHALL run one loop per distinct token, its workload SHALL run single-instance (replicas 1, Recreate), and the channel adapter SHALL NOT poll at all. It receives no update from the router.

Every message, in a topic or not, is forwarded to the signal adapter.

The documented migration SHALL sequence shutdown of the previously-polling adapter before the router starts, so two consumers of one token are never live simultaneously.

#### Scenario: Two bots poll independently, once each
- **WHEN** the router serves two channels with distinct projected tokens
- **THEN** it runs exactly two getUpdates loops — one per token — inside the single pod

#### Scenario: The channel adapter never polls
- **WHEN** the split stack is running
- **THEN** the channel adapter makes no getUpdates call, and its only Telegram API calls are sends and topic creation

#### Scenario: Upgrade never double-polls
- **WHEN** an install migrates from the polling channel adapter to the router-fronted stack following the documented steps
- **THEN** at no point do two getUpdates consumers use the same bot token

#### Scenario: Offset survives the split
- **WHEN** the migration completes
- **THEN** the router resumes from the offset the previous adapter persisted, rather than re-reading old updates
