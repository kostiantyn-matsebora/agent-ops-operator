## MODIFIED Requirements

### Requirement: Conversations bind to any number of channels with per-channel threads
`Conversation.spec.channelRefs` SHALL be a list of channel references and `status.threads` a list of `{channel, threadId}` bindings (**BREAKING**: replaces the single `channelRef`/`threadId`, migration documented). Topic creation SHALL be ensured per bound channel (stable op id per conversation×channel, and completion writes that channel's binding). Thread resolution SHALL match `(channel, threadId)` pairs, whether a signal adapter looks a thread up or the manager checks a reply's channel label against the addressed conversation's bindings. A conversation SHALL dispatch its first unit once at least one binding exists (a broken channel never deadlocks the conversation, its topic catches up later). Single-entry `channelRefs` SHALL behave exactly as the old single-channel model.

#### Scenario: Topics created on every bound channel
- **WHEN** a conversation bound to `home-ops` (telegram) and `web` is reconciled with no thread bindings
- **THEN** ensure-topic ops are enqueued for both channels and each completion lands its own `{channel, threadId}` binding

#### Scenario: One broken channel does not block dispatch
- **WHEN** one bound channel's adapter is down but another channel's topic lands
- **THEN** the conversation dispatches its pending input, and the broken channel's topic is still ensured (regenerated) for later

#### Scenario: Inbound resolves per channel-thread pair
- **WHEN** two channels coincidentally use the same thread id string for different conversations
- **THEN** a thread lookup or the check of a reply's channel label resolves by its own channel's binding only, with no cross-channel collision

### Requirement: Bound channels fully mirror the conversation
Every bound channel SHALL receive the whole conversation: router acks fan out to all bound channels.

A person's message SHALL be delivered to every bound channel EXCEPT the surface it entered on, as a `relay` message whose attribution stays STRUCTURED (`origin`, `sender`), so each surface decides how to mark somebody else's words.

Agent replies SHALL be fanned out by the manager (see below).

The surface a message entered on SHALL be the channel its signal's `agentops.dev/channel` label names. No other source of the surface exists, because a person's message reaches the manager only as a signal.

The binding on that channel is membership proof and never the way the conversation is found.

A surface whose adapter declares `echoesOwnMessages: false` SHALL receive its own users' messages back, and the decision SHALL be made per destination.

Delivery of a user message SHALL NOT be scoped to SIBLING channels.

The origin SURFACE is the only destination excluded, so a conversation bound to one channel still delivers a person's message to that channel when the message entered elsewhere, and a conversation whose surface does not display what a person typed receives it back and renders it.

Surfaces MUST NOT re-ingest their own outbound posts as signals (no relay loops). The rule is load-bearing here, because a message may be delivered toward the same transport it entered through when that transport serves several surfaces.

#### Scenario: Telegram and web chat repeat each other
- **WHEN** a user writes in the telegram topic of a conversation also bound to the web channel
- **THEN** the web channel receives the attributed user message and, later, the same agent reply and acks as telegram

#### Scenario: Two surfaces on one transport
- **WHEN** a conversation binds two surfaces served by one adapter and a person writes on the first
- **THEN** the second receives the message and the first does not, decided by surface rather than by transport

#### Scenario: A viewer receives its own users' messages
- **WHEN** a person types on a surface that has no transport echo of its own
- **THEN** the manager delivers the message to that surface and the viewer renders it, confirming whatever it showed optimistically

#### Scenario: Relay never loops
- **WHEN** a relayed attributed message is posted to another bound channel
- **THEN** it is not fed back to the manager as a new chat signal by any adapter

#### Scenario: The label alone names the origin
- **WHEN** a reply's `agentops.dev/channel` label names one of two bound channels
- **THEN** that channel is excluded and the other receives the message, whichever adapter posted the signal
