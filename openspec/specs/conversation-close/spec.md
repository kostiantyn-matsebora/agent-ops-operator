# conversation-close Specification

## Purpose

`/close`: ending a conversation from a thread, and everything that follows from
the decision that closing is not deleting.

Closing writes a phase and tears down the pod, the MCP ConfigMap and the capacity
slot, while the object, its runs, its results and its context handle all survive —
which is what makes REOPEN mean anything, and why nobody closed anything back
when closing deleted.

Two boundaries are load-bearing: closing has exactly ONE implementation whatever
surface asks for it, and a typed `/close` is bounded by the threads its surface
holds. The close COMMAND is bounded by its credential instead, and records its actor.

## Requirements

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

### Requirement: Closing tears down the conversation's resources
Reaching phase `Closed` SHALL remove the conversation's runtime pod and its
`agentops-mcp-conv-<name>` ConfigMap. The freed capacity SHALL become available
to any waiting `Pending` conversation. A closed conversation SHALL consume no
capacity, SHALL NOT be counted in the pending backlog, and SHALL NOT be a member
of the FIFO waiting set — it will never be given a pod, so leaving it there
would starve a conversation that could use one.

The teardown is driven by the PHASE, not by deletion, since the object now
survives its close.

#### Scenario: Runtime pod and ConfigMap are reclaimed at the close
- **WHEN** a conversation with a runtime pod and an MCP ConfigMap is closed
- **THEN** both objects are removed while the `Conversation` itself remains

#### Scenario: Closing admits waiting work
- **WHEN** the cap is full, a conversation is closed, and a `Pending` conversation is waiting
- **THEN** the pending conversation is admitted

#### Scenario: A closed conversation cannot starve a pending one
- **WHEN** a closed conversation still carries unprocessed inputs and a `Pending` conversation is older
- **THEN** the pending conversation is admitted, because the closed one is not in the waiting set

### Requirement: Closing a working conversation abandons its inflight work
`/close` SHALL be honored immediately even when the conversation is inflight:
the runtime pod is removed mid-run and the farewell message SHALL state that
in-progress work was abandoned.

#### Scenario: Inflight run is abandoned with notice
- **WHEN** `/close` is sent while a work unit is inflight
- **THEN** the conversation reaches phase `Closed` and the farewell message says the in-progress work was abandoned

### Requirement: Topics are archived at the close, and the archive is derivable
The manager SHALL enqueue one `close-topic` operation per bound thread when the
conversation reaches phase `Closed`, and SHALL record each completed archive in
`status.threadsArchived[]`. A bound thread absent from that list is an archive
still owed and SHALL be re-derived by reconciliation.

`close-topic` SHALL therefore NO LONGER be the one operation that is not
re-derivable from CR state. It was the exception only because it was enqueued
while the object was disappearing, leaving nothing to record against; the object
now survives its close, so a failed archive is an ordinary owed operation. EVERY
operation kind is now derivable.

The `agentops.dev/close-topics` finalizer SHALL remain for the one path where
the object really does go away — a `Conversation` deleted without having been
closed, by `kubectl delete` or by autodelete — releasing once the outstanding
operations complete or after a bounded grace period of 2 minutes, so deletion
never wedges on an adapter that is down. Deleting an already-closed conversation
SHALL find its threads archived and release immediately.

#### Scenario: Topic archived on close
- **WHEN** a conversation bound to a channel with a thread is closed
- **THEN** a `close-topic` operation carrying that thread id is delivered to the serving adapter and the channel is recorded in `status.threadsArchived[]`

#### Scenario: A failed archive is re-derived
- **WHEN** an adapter reports a `close-topic` operation as failed for a closed conversation
- **THEN** reconciliation re-enqueues it, because the thread is still missing from `status.threadsArchived[]`

#### Scenario: Down adapter cannot block deletion
- **WHEN** a conversation is deleted and no adapter claims the `close-topic` operation within the grace period
- **THEN** the finalizer is removed and the object is deleted anyway

#### Scenario: Manual deletion of a never-closed conversation archives too
- **WHEN** an operator runs `kubectl delete conversation <name>` on a conversation that was never closed
- **THEN** the bound threads receive `close-topic` operations before the object disappears

#### Scenario: Deleting a closed conversation does not archive twice
- **WHEN** a conversation that was properly closed is deleted
- **THEN** its threads are already recorded as archived, no further `close-topic` is enqueued, and the finalizer releases immediately

### Requirement: /close on a general surface answers with usage
`/close` sent on a channel's general surface (no thread) SHALL be answered with
usage explaining that the command works inside a conversation's thread, and
SHALL NOT be reported as an unknown pipeline and SHALL NOT create a
conversation.

#### Scenario: General-surface close is explained
- **WHEN** a user sends `/close` on a channel's general surface
- **THEN** the reply explains that `/close` is used inside a conversation's thread and no conversation is created

### Requirement: Closing has exactly one implementation
Every close — however it is ordered — SHALL take the same path: a farewell
enqueued to every bound thread, the transition to phase `Closed` with
`status.closedAt` stamped, the teardown of the runtime pod and MCP ConfigMap.

That path SHALL be performed by a `close` task. A `close` task closes one
conversation. A request, whatever surface it came from, enqueues `close` tasks
and does not close a conversation itself.

The archiving of every bound thread, and the freed capacity admitting a
waiting conversation, SHALL follow.

RECURSIVELY, the same sequence SHALL also apply to every LIVE conversation
this one directly caused. There SHALL be exactly one implementation of that
sequence, cascade included, and every originator SHALL call it rather than
reproduce it.

The originators are the `/close` command on a thread, the close command (`POST /command/conversations/{name}/close`, on the command credential, every call carrying an actor, as `conversation-commands` states), the manager's own idle timer, a budget being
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

### Requirement: A closed conversation can be reopened
The manager SHALL offer a reopen that returns a `Closed` conversation to phase
`Idle`, clears `status.closedAt` — which stops the delete clock — and advances
`status.reopens`.

Reopening SHALL leave every materialized ref EXACTLY as it is. Refs are snapshots whose CONTENT is re-read at every use, so a reopen that re-resolved wiring would let a Pipeline edit re-wire a conversation that already exists.

A reopened conversation is the SAME conversation with the same profile and the same capabilities, or it is a new conversation wearing an old name.

A reopen whose referenced `AgentProfile` or `Channel` no longer exists SHALL FAIL, naming the missing object. A ref already missing at accept SHALL be refused with `409`. A ref that disappears after accept SHALL send the task dead as `precondition_failed`.

It SHALL NOT partially reopen and SHALL NOT silently drop a binding.

Continuity SHALL be restored only where it was promised: under a runtime whose
`contextStorage` keeps context on a volume the agent resumes with its workspace
and its context handle; under `none` it answers fresh and says so.

The manager SHALL announce the reopen on every bound thread.

The announcement is the MANAGER's, not each adapter's — a closing thread already receives a farewell from the manager, and synthesizing the reopen adapter-side would put it on whichever surface implemented it and leave the others silently starting to work again.

#### Scenario: Reopen restores the same conversation
- **WHEN** a closed conversation is reopened
- **THEN** it returns to `Idle` with `status.closedAt` cleared, and its profile, channel bindings, toolsets, MCP configs, recorded runs and context handle are unchanged

#### Scenario: Reopen names a missing ref
- **WHEN** a reopen is requested for a conversation whose profile no longer exists
- **THEN** it is refused at accept with `409` naming that profile and the conversation stays `Closed`

#### Scenario: Every bound thread is told
- **WHEN** a conversation bound to two channels is reopened
- **THEN** both threads receive a notice that the conversation is live again, exactly once per reopen

### Requirement: Reopening re-establishes threads through ensure-topic
A reopen SHALL re-establish each bound thread by enqueueing an ordinary
`ensure-topic` operation carrying the archived thread id as an OPTIONAL HINT,
and SHALL update `status.threads[]` from whatever the adapter returns.

There SHALL be no `reopen-topic` operation kind. Most transports cannot
un-archive, so most implementations of a new kind would be a second name for
`ensure-topic`; the hint inverts the cost, because an adapter that ignores it is
already correct. Whether a transport can un-archive is transport knowledge, and
the manager holds none.

The operation id SHALL remain stable per conversation × channel while
incorporating the reopen count, so the request is still derivable by
reconciliation and cannot dedup against the original topic creation.

The reopen announcement SHALL be enqueued AFTER the thread is re-established, so
it lands somewhere that can receive it.

#### Scenario: An adapter that can un-archive continues the same thread
- **WHEN** a conversation is reopened on a transport whose adapter honours the hint
- **THEN** the same thread id is returned and recorded, and the conversation continues where it left off

#### Scenario: An adapter that ignores the hint is still correct
- **WHEN** a conversation is reopened on a transport that cannot un-archive
- **THEN** a fresh thread is opened, its id is recorded, and nothing fails

#### Scenario: A reopen's ensure-topic is not suppressed
- **WHEN** a conversation that already had a topic is reopened
- **THEN** the `ensure-topic` operation reaches the adapter rather than deduping against the original topic creation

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

### Requirement: A close may carry a reason, and a coordinator's close must carry one

`status.closeReason` SHALL be stamped beside `closedAt` when a close supplies
one. A close issued by a conversation that is itself a Coordinator's root —
on itself, or on a DIRECT member it caused — SHALL require a reason and
SHALL be refused without one.

A close issued by a member that is not a Coordinator's root SHALL NOT require
a reason. A cascade close takes the reason of the close that started it.

CLOSE REACH IS ONE HOP, the same `causedBy` link result-routing and the
cycle guard use, never the whole subtree. A conversation SHALL be unable to
close anything it did not directly cause, EXCEPT ITSELF: a Coordinator's
root MAY always close its own conversation.

Reaching a deeper descendant means asking the direct member to close it. That
member's own close then cascades to ITS members, keeping the same
`closeReason` verbatim (design.md's recursive close-cascade rule).

#### Scenario: Reason recorded
- **WHEN** a coordinator closes a direct member with a reason
- **THEN** the member is `Closed` with that `closeReason`

#### Scenario: Root close without a reason
- **WHEN** a Coordinator's root closes itself, or a direct member it caused, with no reason
- **THEN** the request is refused as missing a reason, and the conversation is unchanged

#### Scenario: Out of scope — another conversation's member
- **WHEN** a coordinator asks to close a conversation another conversation caused
- **THEN** the request is refused naming the target as out of scope, and the conversation is unchanged

#### Scenario: Out of scope — a member's own member
- **WHEN** a conversation asks to close a conversation two hops below it (its member's own member)
- **THEN** the request is refused naming the target as out of scope, and closing the direct member instead cascades to it

### Requirement: Deleting a conversation cascades to its already-closed descendants
Deleting a `Closed` conversation SHALL first recursively delete every
conversation reachable from it by `causedBy`, at any depth, tolerating one that is
already gone (`NotFound`). It SHALL do so before deleting the named
conversation itself.

That order SHALL be the order of tasks. The request enqueues one `delete` task
per descendant, deepest first, then one for the named conversation, all on the
ROOT conversation's ordering key. A task is claimable only after the one before
it settled.

This mirrors the close cascade above (`Closing has exactly one
implementation`): a coordination's members are never left orphaned,
unreachable and occupying the API after their root is gone.

Every descendant this cascade reaches SHALL already be `Closed` by the time
its ancestor is, because the close cascade closes an entire subtree before
any of it can be deleted.

This requirement therefore never meets a live descendant, and needs no
"descendant not yet closed" refusal state of its own.

The cascade acts on each descendant DIRECTLY, the way the manager closes
one directly rather than through a surface.

A member holds no channel binding of its own, so the surface-bound reach
that governs deleting the NAMED conversation does not apply to the
descendants the cascade reaches on its behalf.

A `delete` task for a conversation that is already gone SHALL succeed. It
SHALL NOT go dead for `not_found`. This is the one stated exception to
`not_found` being terminal, because an absent target is the outcome the caller
wanted.

Deletion's own per-descendant notice (`delete-conversation` on every bound
thread) still applies to each conversation the cascade deletes — which is
typically none, since a member binds no human channel. This is exactly how
it already applies to the one conversation named directly.

#### Scenario: Deleting a root deletes its closed members too
- **WHEN** a root with three closed members is deleted
- **THEN** all three members are deleted along with the root, each by its own task

#### Scenario: A nested member's own members are reached too
- **WHEN** a deleted root's member is itself a closed Coordinator's root with its own closed members
- **THEN** the cascade reaches every one of them, at every depth

#### Scenario: An already-gone descendant is tolerated
- **WHEN** a member was already deleted by some other path before its root's deletion is requested
- **THEN** the root's deletion proceeds, treating the missing member as already gone

#### Scenario: The cascade never meets a live descendant
- **WHEN** a root's deletion cascade reaches any of its descendants
- **THEN** each one is already `Closed`, because closing the root cascaded to it first

#### Scenario: A member's deletion is ordered before its root's
- **WHEN** a root with closed members is deleted
- **THEN** the root's task is not claimable until every member's task has settled

### Requirement: A cascading close closes descendants before the ancestor

When a close cascades over a `causedBy` subtree, the manager SHALL close
every descendant before the conversation whose close started the cascade.
Within the subtree the same order holds at every level: a member's own
members close before that member.

That order SHALL be the order of tasks.

- The request enqueues one `close` task per live descendant, deepest first.
- It then enqueues one for the conversation whose close started the cascade.
- All of them carry the ROOT conversation's ordering key.
- A task is claimable only after the one before it settled.

Every closed conversation in the cascade SHALL carry the same `closeReason`
verbatim, unchanged.

A failure part-way through the walk SHALL leave an OPEN ancestor over a
partly closed subtree, never a closed ancestor over open members. The open
ancestor stays reachable, and a repeated close resumes the walk.

A member task that goes dead settles its key, so the ancestor's task becomes
claimable.

The ancestor's `close` task SHALL therefore check its descendants when it runs.
It SHALL close any descendant still open itself before closing the ancestor.
It SHALL go dead as `precondition_failed` rather than close the ancestor over a
descendant it could not close.

The walk SHALL sweep once more after the ancestor closes. A run on the
still-open ancestor may have invoked a member after the first walk listed.

A Closed conversation SHALL be refused when it calls `invoke`.

A member created by an `invoke` that read its caller as open just before the
close landed SHALL be closed by that same call.

- The call re-reads the caller after the member exists.
- It closes the member with the caller's reason when it finds the caller
  Closed.

That re-read and the second sweep cover each other:

- If the close landed before the re-read, the call closes the member.
- If it lands after, the second sweep runs after the close write, which is
  after the member was created, and finds it.

No third sweep is needed.

The same holds at every level. Each member's own close repeats the walk and
the refusal, so a grandchild invoked by a member that is being closed is
found by that member's second sweep, and not after it.

#### Scenario: Children first
- **WHEN** a root with two open members, one of which has an open member of its own, is closed with a reason
- **THEN** the grandchild closes first, then its parent, then the sibling, and the root last, all with that reason

#### Scenario: A failure leaves the root open
- **WHEN** closing one member fails part-way through a root's cascade
- **THEN** the root is still open, the members already walked are closed, and a second close on the root resumes from the open ones

#### Scenario: A dead member task does not close the root over an open member
- **WHEN** a member's `close` task goes dead and the root's task then becomes claimable
- **THEN** the root's task closes the open member itself, or goes dead as `precondition_failed` and leaves the root open

#### Scenario: Already-closed descendants are skipped
- **WHEN** a cascade reaches a member that is already `Closed`
- **THEN** it is left as it is, with its own `closeReason`, and the walk continues

#### Scenario: A member invoked during the walk is closed too
- **WHEN** a run on the still-open ancestor invokes a new member after the cascade listed its members
- **THEN** the second sweep after the ancestor closes finds that member and closes it with the same reason

#### Scenario: A close lands while a member is being created
- **WHEN** a conversation's close lands after its `invoke` read the caller as open and before the member exists
- **THEN** the call closes the new member with the caller's reason and is refused naming the closed caller

#### Scenario: A closed caller creates no member
- **WHEN** a conversation that is already `Closed` calls `invoke`
- **THEN** the call is refused, no member is created, and the refusal names the closed caller

### Requirement: A close, a delete and a reopen are performed by tasks
A close, a delete and a reopen SHALL be accepted and answered as
`async-operations` states. The conversation reaches its new phase when the task
succeeds, and the task is the record of whether it did.

A delete SHALL NOT enqueue a close as a side effect.

A reopen whose referenced `AgentProfile` or `Channel` is already missing SHALL
be refused at accept as the modified reopen requirement states. One that goes
missing after accept SHALL send its task dead as `precondition_failed`, naming the
missing object. Either way the conversation SHALL stay `Closed`.

#### Scenario: A close reaches Closed when its task succeeds
- **WHEN** a close is accepted
- **THEN** the conversation reaches `Closed` when the task succeeds

#### Scenario: A reopen over a profile deleted after accept sends its task dead
- **WHEN** a reopen is accepted and the conversation's profile is deleted before the task runs
- **THEN** the task goes dead as `precondition_failed` naming the profile and the conversation stays `Closed`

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
