## ADDED Requirements

### Requirement: A chat signal is a new request or a reply

A `chat` signal SHALL cover two cases, told apart by the signal's optional `conversationId` field:

| Case | The `initiationId` | Outcome |
|---|---|---|
| a new request on a general surface | a fresh id minted by the adapter, `conversationId` absent or null | opens a conversation, as this capability states |
| a reply in a bound thread | the thread's `correlationId`, propagated, with the conversation's `conversationId` | appended to the conversation that field addresses, as `signal-adapter-contract` states |

No second lane SHALL carry either case. The manager SHALL NOT accept a person's reply on any route other than `POST /signal/inbound`.

A signal adapter fronting a surface SHALL tell the two cases apart by whether the update arrived inside a thread. For a thread it SHALL resolve the thread's `conversationId` and `correlationId` through the signal contract and SHALL post nothing when the thread is unknown.

#### Scenario: One lane for both cases

- **WHEN** a person starts a request on a general surface and later replies in the thread it opened
- **THEN** both arrive as chat signals on `/signal/inbound`, the first with a fresh `initiationId` and the second with the thread's `correlationId` and the conversation's `conversationId` field

#### Scenario: A reply in an unknown thread posts nothing

- **WHEN** a person writes in a thread no conversation holds
- **THEN** the adapter's lookup answers 404, it posts no signal, and no conversation is created or adopted

### Requirement: A typed command in a thread is interpreted by the manager

A reply whose whole text is a command the manager recognizes in a thread, `/close` or `/exit` with the optional bot suffix, SHALL be performed by the manager and SHALL NOT become an input.

The interpretation SHALL be the manager's, so a surface needs no knowledge of what a command does.

A typed command SHALL reach the manager as an ordinary reply signal. The proof of membership SHALL be that the addressed conversation is bound to the labelled channel.

Any other reply text, including text that merely begins with a slash, SHALL be an input.

#### Scenario: A typed close is performed

- **WHEN** a reply whose text is `/close` arrives as a signal for an open conversation bound to the labelled channel
- **THEN** the conversation is closed through the one close implementation and no input is appended

#### Scenario: Prose that begins with a slash is an input

- **WHEN** a reply reads `/close the maintenance window once the rollout drains`
- **THEN** it is appended as an input and nothing is closed

## MODIFIED Requirements

### Requirement: Conversations originate only from served signal sources

A Conversation SHALL be created only from a signal routed against a
`SignalSource` served by a Ready `Pipeline`.

- A general-surface message (no thread id) SHALL arrive as a normalized
  signal from a chat `SignalSource`, never created directly by the channel
  router.
- No channel SHALL supply a default profile.
- Resolution SHALL NOT fall back to any creation-timestamp ordering among
  pipelines.

Every general-surface message that can open or continue a conversation SHALL
become a `Signal` first (`signal-persistence`), bare or addressed with a
task. A command that only answers is the exception, below.

- Every decision in this requirement is the signal CONSUMER's.
- It is made on that `Signal`, never in the inbound call.
- The surface is told by the consumer, through the channel-operation queue, fire-and-forget. The `Signal` records the drop reason either way.

A source served by several Ready Pipelines fans a signal out to all of them,
one conversation each. The chat lane is the ONE exception, for a message
addressing no Pipeline: a person asked one question and is owed one answer.

A bare general-surface message SHALL be routed only when the answering
Pipeline is UNAMBIGUOUS:

| Ready Pipelines listing the chat source | Outcome |
|---|---|
| exactly one | the message routes to it |
| two or more | no Conversation, `Signal` `Dropped` with reason `ambiguous`, the surface answered with the Pipelines and the addressed form |
| none | `Wired=False`, `Signal` `Dropped` with reason `unclaimed`, the drop reason returned to the surface |

The lane is told apart by the signal's kind, which the `Signal` carries. No
`SignalSource` or adapter declaration SHALL mark a source as a chat lane.

An addressed message SHALL be routed by the name it carries, however many
Pipelines list the source.

A message arriving inside a thread SHALL be a reply, a chat signal carrying the thread's `correlationId` and its conversation's `conversationId`. It continues the addressed Conversation as `signal-adapter-contract` states.

It SHALL need no pipeline address, SHALL spend no cooldown, and SHALL NOT require its source to be claimed.

#### Scenario: Bare chat message opens a conversation when one agent serves the surface

- **WHEN** a user sends `check the disk` on a channel's general surface and
  exactly one Ready Pipeline lists the paired chat `SignalSource`
- **THEN** a consumer creates the conversation from its `Signal` with that
  Pipeline's profile and channel set, and the source's `receivedTotal`
  increments

#### Scenario: Ambiguous bare message is answered with the choices

- **WHEN** a user sends a bare message on a surface two Ready Pipelines serve
- **THEN** no Conversation is created, its `Signal` records `Dropped` with
  reason `ambiguous`, and the surface receives the available Pipelines with
  the `/<pipeline> <task>` form to use

#### Scenario: A non-chat signal on the same shared source still fans out

- **WHEN** an alert arrives on a source two Ready Pipelines serve
- **THEN** both Pipelines open a conversation, because no person is waiting on a
  single answer and no address could have been given

#### Scenario: Addressing works however many pipelines serve the surface

- **WHEN** a user addresses a Pipeline by name on a surface served by several
- **THEN** the conversation is created for the named Pipeline, with its profile
  and capabilities, and no ambiguity arises

#### Scenario: Unserved chat source drops with a reason

- **WHEN** a general-surface message arrives for a chat source no Ready Pipeline
  serves
- **THEN** no conversation is created, the source reports `Wired=False`, its
  `Signal` records `Dropped` with reason `unclaimed`, and the user receives
  the drop reason on the originating surface

#### Scenario: No timestamp tiebreak remains

- **WHEN** two Ready Pipelines serve the same chat source and a bare
  general-surface message arrives
- **THEN** it is refused as ambiguous rather than resolved by pipeline creation
  order

#### Scenario: Thread replies need no address

- **WHEN** a user replies inside a conversation's thread with no prefix, on a
  surface served by several Pipelines
- **THEN** the reply, a chat signal carrying the thread's `correlationId` and `conversationId`, is appended to that conversation as an input, unaffected by this rule

#### Scenario: Topic messages are not originations

- **WHEN** a message arrives in a topic the manager does not recognize
- **THEN** the signal adapter's lookup finds no conversation, it posts no signal, and no conversation is adopted or created

### Requirement: Chat signals carry their originating surface

A chat signal SHALL carry `kind: chat` and the reserved labels
`agentops.dev/channel` (the originating `Channel` name) and optionally
`agentops.dev/sender`. A reply SHALL additionally carry the `conversationId` field, which a new request does not, and the field is not a label. The manager SHALL reject a `chat` signal without
`agentops.dev/channel` rather than accept one it cannot answer.

The label is the surface of record. It names where an answer goes, and for a reply it names the surface excluded from the delivery of the person's own message.

#### Scenario: Reply lands on the originating surface

- **WHEN** a chat signal opens a conversation
- **THEN** acks and output reach the originating channel and every other channel
  bound by the claiming Pipeline

#### Scenario: Unaddressable chat signal is refused

- **WHEN** a `chat` signal arrives without `agentops.dev/channel`
- **THEN** `/signal/inbound` rejects it naming the missing label

#### Scenario: The label drives the exclusion

- **WHEN** a reply labelled with one bound channel arrives
- **THEN** the person's message is delivered to the conversation's other bound channels and not to the labelled one
