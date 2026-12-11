## ADDED Requirements

### Requirement: A reply to a closed conversation never opens another

A reply addressing a conversation in phase `Closed` by its `conversationId` SHALL be refused. It SHALL NOT start a conversation under the same `correlationId`, SHALL NOT append an input and SHALL NOT reopen the conversation.

The manager SHALL tell the surface the reply came from, as a notice on that surface's thread of the closed conversation. The notice SHALL say the conversation is closed and that it can be reopened, and SHALL name where reopening is done.

The signal SHALL be dropped with reason `conversation_closed`, recorded on its `Signal`.

Reopening SHALL stay a separate verb. A person's reply SHALL NOT be a way to reopen, because a reopen re-establishes threads and announces itself on every bound surface, and a stray reply is not that decision.

A conversation's identity is its `ID`, and the `Name` is reusable. A reply that addresses a closed conversation SHALL be refused even when an open conversation shares its `correlationId`.

#### Scenario: A reply to a closed conversation is told it is closed

- **WHEN** a person replies in the thread of a closed conversation
- **THEN** the thread receives a notice that the conversation is closed and can be reopened, no input is created and no conversation is opened

#### Scenario: The reply does not reopen it

- **WHEN** a reply is refused for a closed conversation
- **THEN** the conversation is still `Closed` and `status.reopens` is unchanged

#### Scenario: A new conversation is not opened under the old id

- **WHEN** a reply for a closed conversation is refused
- **THEN** no conversation exists with that `correlationId` beyond those that existed before the reply

## MODIFIED Requirements

### Requirement: /close ends a conversation from its thread
A message whose text is the command `/close` (optionally bot-suffixed, e.g.
`/close@SomeBot`) sent in a conversation's thread SHALL end that conversation.
It reaches the manager as a reply signal, and the manager SHALL interpret it on the reply path BEFORE it becomes a reply
input, post a farewell message to every bound thread, and move the
`Conversation` to phase `Closed`. The command SHALL be accepted from any sender
able to post in the thread, and no additional authorization is required.

Closing SHALL NOT delete the object. A closed conversation is inert but intact:
its `spec`, its materialized refs, its `status.runs[]`, its `runtimeContextId`
and its volume state all survive, which is what makes it reopenable. Deletion is
a SEPARATE verb with its own trigger, window and flag.

A message arriving in a CLOSED conversation's thread SHALL be refused as `A reply to a closed conversation never opens another` states, and SHALL create no input.

A closed conversation dispatches nothing, so an appended input would wait forever on a surface where somebody is expecting an answer.

#### Scenario: Close does not delete the conversation
- **WHEN** a user sends `/close` in a conversation's thread
- **THEN** the `Conversation` object remains at phase `Closed` with `status.closedAt` stamped, and no reply input is appended to it

#### Scenario: Close is not handed to the agent
- **WHEN** a user sends `/close` in a thread
- **THEN** no runtime work unit is dispatched for that text

#### Scenario: Bot-suffixed form works
- **WHEN** a user sends `/close@AgentOpsBot` in a thread
- **THEN** the conversation is closed exactly as for `/close`

#### Scenario: A reply into a closed thread is answered, not swallowed
- **WHEN** a user posts in the thread of a conversation that is already closed
- **THEN** the surface receives a notice that the conversation is closed and can be reopened, and no input is created

### Requirement: Closing has exactly one implementation
Every close — however it is ordered — SHALL take the same path: a farewell
conversation. A request, whatever surface it came from, enqueues `close` tasks
and does not close a conversation itself.

The archiving of every bound thread, and the freed capacity admitting a
waiting conversation, SHALL follow.

RECURSIVELY, the same sequence SHALL also apply to every LIVE conversation
this one directly caused. There SHALL be exactly one implementation of that
sequence, cascade included, and every originator SHALL call it rather than
reproduce it.

The originators are the `/close` command on a thread, the close command of `conversation-commands`, the manager's own idle timer, a budget being
exceeded, a Coordinator's own MCP `close` verb, and a member's `escalate`. What differs between them
is WHO decided and what the farewell says.

A close issued by a Coordinator's root on itself or on a direct member it
caused still REQUIRES a reason, unchanged from `A close may carry a
reason, and a coordinator's close must carry one`.

A close driven by a member's `escalate` carries the escalation message as its
reason. A close driven by a budget being exceeded carries the reason
`budget-exceeded`, and no caller supplies one.

The cascade carries that reason VERBATIM to every conversation it reaches.

A close issued by any other originator — `/close`, the close command, the idle timer —
carries no required reason, and the cascade it drives propagates none.

The farewell SHALL be enqueued before the status write, because a thread that
simply stops is indistinguishable from a fault.

It SHALL carry a STABLE operation id per conversation × channel × reopen
count, so a close whose status write fails and is retried says goodbye once
rather than once per attempt. The close handler SHALL be idempotent, so a
task delivered twice closes once.

A cascaded close follows the SAME farewell rule on each conversation it
reaches — its own bound threads, if it has any. A member typically has none.

**NO CHANNEL OR SIGNAL ROUTE CLOSES A CONVERSATION BY NAME.** No channel adapter
contract operation and no CRD field closes a conversation. A person's typed `/close` is a message the manager interprets. The one external verb is the close command, on a dedicated credential that pairs every call with an actor.

The Coordinator's MCP `close` verb is not an external caller's. It is
reachable only from inside a coordination tree, and only on the calling
root itself or a direct member it caused.

Deleting and reopening are separate verbs with their own rules and are not
a way to close. Deleting's cascade is the requirement added in this file.

#### Scenario: A batch close is N ordinary closes
- **WHEN** a caller closes several conversations
- **THEN** each is its own close command, each becomes its own `close` task with its own invocation id, and a cascade's tasks share one ordering key

#### Scenario: Teardown is identical whatever ordered the close
- **WHEN** a conversation is closed by the close command, by a hand-typed `/close`, or by the manager's idle timer
- **THEN** its threads are archived, its runtime pod and MCP ConfigMap are reclaimed, and freed capacity admits a waiting conversation — identically in all three cases

#### Scenario: Every close says goodbye, exactly once
- **WHEN** a close is attempted more than once because its status write failed or its task was redelivered
- **THEN** the farewell reaches every bound thread exactly once, and a close following a reopen is owed its own

#### Scenario: No remote close verb exists
- **WHEN** an adapter looks for a `/channel/*` or `/signal/*` route that closes a conversation by name
- **THEN** there is none, and a close from outside travels the close command or a typed `/close`

#### Scenario: /close cascades to a root's members
- **WHEN** a user sends `/close` in the thread of a root with two live members
- **THEN** the root and both members move to phase `Closed`, each torn down and archived exactly as the root is, with no reason recorded on any of them

#### Scenario: The idle timer's close cascades too
- **WHEN** the manager's idle timer closes a root that still has live members
- **THEN** every live member closes with it, through the same cascade, with no reason recorded

#### Scenario: A coordinator's own reasoned close still propagates its reason
- **WHEN** a Coordinator's root closes itself with a reason, through its MCP `close` verb
- **THEN** every member the cascade reaches is `Closed` with that SAME reason, verbatim

### Requirement: A surface's close reach is bounded by the threads it holds
A typed `/close` SHALL end only a conversation whose thread the person typed it in.

A surface SHALL NOT be able to close a conversation it holds no thread on, because a typed command needs a thread of that conversation, and the binding on the labelled channel is the proof of membership.

This SHALL be reported as a bounded reach, naming the binding that would extend it, and never as a permission error.

The close, reopen, delete and reset-context COMMANDS are bounded differently. Their reach is the credential's: any conversation in the install, as `conversation-commands` states. The binding does not bound them, because the caller is an operator application and holds no thread. Every command records its actor.

Delete SHALL refuse any conversation that is not already `Closed`, by whichever route it was asked.

The bound applies to SURFACES. It does not describe the manager, which holds no threads and closes conversations directly.

#### Scenario: An observed conversation cannot be closed
- **WHEN** a person on a surface attempts to close, by a typed command, a conversation the surface holds no thread on
- **THEN** the close does not happen and the reason names the missing channel binding

#### Scenario: Reach follows the binding
- **WHEN** a channel is added to a conversation's pipeline and a thread is bound
- **THEN** a person on that surface can close the conversation by typing

#### Scenario: Delete and reopen reach through the binding
- **WHEN** an application holding the command credential deletes or reopens a closed conversation none of its surfaces holds a thread on
- **THEN** the manager performs it and records the actor, because a command's reach is the credential's and not the binding

#### Scenario: Delete refuses a conversation that is not closed
- **WHEN** a caller asks to delete a conversation that is `Idle`, `Queued` or `Working`
- **THEN** the request is refused with a reason naming the missing step, and the conversation is NOT closed as a side effect

### Requirement: Deletion tells every bound thread that the conversation is gone
When a `Conversation` is deleted — by autodelete, by the delete command, or
by `kubectl delete` — the manager SHALL enqueue one `delete-conversation`
operation per bound thread before releasing the close-topics finalizer, and
SHALL NOT enqueue `close-topic` on that path.

This SHALL happen whether or not the conversation was closed first. A closed
conversation's threads were told it could be reopened, and deletion makes that false,
so correcting it is the point.

The finalizer SHALL wait for those operations to complete or for the existing
bounded grace of 2 minutes, whichever comes first, and SHALL then release
regardless. The operation is NOT re-derivable, because the object is disappearing, so
there is nowhere to record what is owed. A deletion SHALL never be wedged
by an adapter that is down or that does not implement the kind.

#### Scenario: A closed conversation's threads are corrected on deletion
- **WHEN** a conversation that was closed, and whose threads were archived, is deleted
- **THEN** each bound thread receives a `delete-conversation` operation saying the conversation is gone

#### Scenario: Deletion is not wedged by a silent adapter
- **WHEN** no adapter completes the `delete-conversation` operation within the grace
- **THEN** the finalizer releases and the object is deleted anyway
