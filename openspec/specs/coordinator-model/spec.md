# coordinator-model

## Purpose
The `Coordinator` CRD is the wiring for a COMPOSITION: what feeds a coordinating agent, where it escalates to people, and the typed list of agents it may invoke.

## Requirements

### Requirement: The agents list is the whole outbound reach

`spec.agents[]` SHALL be a list of entries, each `{name, description}` plus
EITHER `capabilityRef` OR `coordinatorRef`, mutually exclusive by CEL. The
Coordinator SHALL be able to invoke exactly the objects this list names and no
other object of any kind.

- A `capabilityRef` entry invokes an AgentCapability as a plain member.
- A `coordinatorRef` entry NESTS. The invoked Coordinator's own root opens as
  the member, and the member's own `coordinatorRef` (`conversation-provenance`)
  is set to name that invoked Coordinator.
- `description` SHALL be required and non-empty, on the entry rather than the
  target, so two Coordinators may describe one differently.
- An entry MAY carry `workspace` (`own` or `shared`, default `own`) and
  `repoContext` (`load` or `omit`, default `load`). Both are properties of the
  entry, so two Coordinators may invoke one capability differently. Their
  behaviour is specified by `member-workspace-sharing` and `member-repo-context`.

#### Scenario: An entry without a description is refused
- **WHEN** an `agents[]` entry omits `description`
- **THEN** the API server rejects the manifest

#### Scenario: An entry naming both refs is refused
- **WHEN** an `agents[]` entry carries both `capabilityRef` and `coordinatorRef`
- **THEN** the API server rejects the manifest

#### Scenario: An entry naming neither ref is refused
- **WHEN** an `agents[]` entry carries neither `capabilityRef` nor `coordinatorRef`
- **THEN** the API server rejects the manifest

#### Scenario: Invoking outside the list fails
- **WHEN** the coordinating agent asks to invoke an AgentCapability or Coordinator its own Coordinator does not list
- **THEN** the request is refused naming the Coordinator, and no conversation is created

#### Scenario: An entry omits the checkout's context
- **WHEN** an `agents[]` entry declares `repoContext: omit` and the checkout holds a `CLAUDE.md` and skills
- **THEN** that entry's members run without them, and another Coordinator listing the same capability without the field still loads them

#### Scenario: The two new fields default to today's behaviour
- **WHEN** an entry omits `workspace` and `repoContext`
- **THEN** its members own their workspace directory and load the checkout's context

#### Scenario: Two Coordinators invoke one capability differently
- **WHEN** Coordinator A lists capability `dev` with `workspace: shared` and Coordinator B lists it with no `workspace`
- **THEN** members opened through A share their owner's tree and members opened through B own theirs

### Requirement: Readiness names every member that is not

`Ready` SHALL be False, naming each of them, when any listed `capabilityRef` or
`coordinatorRef` does not resolve, or resolves to an object whose own `Ready`
is False. A Coordinator that is not Ready SHALL claim nothing.

`Ready` SHALL also be False, naming the entry, when an entry declares
`workspace: shared` and the workspace claim the Coordinator's own root would
resolve is absent, because an ephemeral workspace cannot be shared.

Resolution SHALL track the Coordinators already visited on the current path
and detect a STATIC `coordinatorRef` cycle — one reachable with no
conversation involved. A Coordinator whose own name reappears on that path
SHALL be `Ready=False` naming the cycle, rather than recursing.

This is a separate guard from the `invoke`-time one below, which walks a
live conversation's `causedBy` chain instead of the static ref graph.

#### Scenario: A dangling member
- **WHEN** an `agents[]` entry names an AgentCapability or Coordinator that does not exist
- **THEN** the Coordinator's `Ready` is False with the entry's name in its message
- **AND** signals on its sources are not routed to it

#### Scenario: Two Coordinators list each other
- **WHEN** Coordinator A's `agents[]` names a `coordinatorRef` to B, and B's own `agents[]` names one back to A
- **THEN** both A and B are `Ready=False` naming the cycle, and neither claims anything

#### Scenario: A shared entry with no workspace claim
- **WHEN** an entry declares `workspace: shared` and the Coordinator's root would resolve no workspace claim
- **THEN** `Ready` is False with the entry's name in its message, and its sources are not routed to it

#### Scenario: A shared entry with a claim
- **WHEN** an entry declares `workspace: shared` and the Coordinator's root resolves a workspace claim
- **THEN** `Ready` is not affected by the entry

### Requirement: Limits and escalation channels are snapshotted onto the conversation opened

The Coordinator's limits SHALL be snapshotted onto every conversation it
opens. Its `channelRefs` SHALL be snapshotted as
`spec.escalationChannelRefs` onto an UNCAUSED root only. A member never
binds it (coordination-escalation).

The field keeps its `escalation` name because it is the stored field the
snapshot rule and `escalate` already read, and renaming it would strand
every open incident. Its meaning has widened: it IS the root's bound
channel set, not only the channels an escalation opens.

The snapshot is read once, at creation, so editing the Coordinator
afterward changes neither the budget nor the channels of an incident
already in flight.

A nested Coordinator's budget snapshot is its own, independent of any
ancestor's.

#### Scenario: A limit edit does not reach a running incident
- **WHEN** a Coordinator's `maxAgents` is lowered while one of its incidents is open
- **THEN** that incident keeps the value it was created with

#### Scenario: A channel edit does not reach a running incident
- **WHEN** a Coordinator's `channelRefs` changes while one of its roots is already open
- **THEN** that root keeps the channels it was created with

#### Scenario: A nested Coordinator's budget is independent
- **WHEN** a member conversation is itself a Coordinator's root and its own `maxAgents` is reached
- **THEN** only that member and its own members close `budget-exceeded`, and its ancestors are unaffected

### Requirement: An invoke is refused when it would cycle the Coordinator graph

The manager SHALL collect the calling conversation's OWN `coordinatorRef`,
then walk its `causedBy` chain to the uncaused root collecting each
ancestor's `coordinatorRef`.

An `invoke` whose target resolves to a Coordinator already in that list
SHALL be refused as a cycle, whether the repeat is immediate or reached
through other Coordinators.

This is a live-conversation check, distinct from the static `agents[]` graph
the Readiness requirement walks.

A Coordinator BUILT self-referential — its own `agents[]` already names itself
at creation — is already `Ready=False` and never runs, so that shape never
reaches this check.

What this check catches instead is `agents[]` EDITED into a cycle after a
chain already running through it was created.

The edit turns every Coordinator on the new cycle `Ready=False` for FUTURE
admissions, but a conversation already in flight is not re-validated against
Readiness on each `invoke` — this check is what stops it completing the cycle
anyway.

Only a `coordinatorRef` entry can ever be the repeated target. A
`capabilityRef` entry names an AgentCapability, a different CRD kind that
carries no `agents[]` of its own to invoke from (`agent-capability-model`).

#### Scenario: Direct self-invoke refused
- **WHEN** a Coordinator's conversation is already running when its `agents[]` is edited to add a `coordinatorRef` entry naming that same Coordinator, and the conversation invokes it
- **THEN** the invoke is refused naming the cycle, and no conversation is created

#### Scenario: Indirect cycle refused
- **WHEN** Coordinator A invokes B, B invokes C, and C's `agents[]` is then edited to add a `coordinatorRef` back to A, which C invokes
- **THEN** the invoke is refused naming A as the repeated ancestor

### Requirement: Deleting a Coordinator cascades nothing

Deleting a Coordinator SHALL leave every conversation it started exactly as it
is — open roots keep running on their snapshot and end by budget or by hand —
as deleting a Pipeline does. No finalizer and no ownerRef ties a conversation
to its Coordinator.

#### Scenario: Coordinator deleted mid-incident
- **WHEN** a Coordinator is deleted while one of its roots has open members
- **THEN** the root and its members are unchanged, a later `escalate` opens threads on the snapshotted channels, and the budget still closes it

### Requirement: A Coordinator claims sources and names its channels

A `Coordinator` SHALL carry `signalSourceRefs`, claimed exactly as a
Pipeline claims — shareable, fanned out, counted in `Wired` — and
`channelRefs`.

`channelRefs` bind to the uncaused root at creation, the same way a
Pipeline's `channelRefs` bind to every conversation it creates
(coordination-escalation).

They are no longer escalation-only. A human may reply from the moment the
root exists. Escalating is a message posted through that already-open
channel, never what opens it.

It SHALL carry the six capability fields for the coordinating agent itself,
inline or by `capabilityRef` with the same exclusivity a Pipeline has.

#### Scenario: A Coordinator and a Pipeline share a source
- **WHEN** a Pipeline and a Coordinator both list one source and a signal is admitted there
- **THEN** two conversations open, one per claimant, and the source's `Wired` count is two

#### Scenario: A thread opens at admission, not at escalation
- **WHEN** a signal opens a Coordinator's conversation
- **THEN** a thread is created on each of its `channelRefs` at once
- **AND** a human reply there is an ordinary input before the agent ever escalates

#### Scenario: Escalation channels open no thread at admission
- **WHEN** a signal opens a Coordinator's conversation
- **THEN** threads open only on its `channelRefs`, at admission
- **AND** escalating opens no thread of its own

### Requirement: A root's work unit is framed as coordination

The work unit the manager hands a runtime for a conversation carrying
`coordinatorRef` SHALL frame the run as coordination, not as a repository
agent's task.

The framing SHALL carry:

| Part | Content |
|---|---|
| the input | the signal, the person's message, or the member's result, verbatim |
| who it came from | a claimed source, a person on a channel, a member by its `agents[]` entry name, or the manager |
| the delivery section | the same output-format section every work unit carries |

The framing SHALL NOT carry:

- a repository checkout to read
- an agent definition file to adopt
- a fallback role to act in "within your tools"

The AgentProfile's `systemPrompt` SHALL still be appended, unchanged. That
text, and the chart's `systemPromptPrefix` that feeds it, remain the
adopter's surface for instructions, guardrails and install specifics.

A conversation carrying `causedBy` and no `coordinatorRef` SHALL keep the
work unit it has today. A member is a domain agent, and a domain agent may
have a repository.

#### Scenario: A nested Coordinator's root is not dispatched as a member
- **WHEN** a conversation carries both `causedBy` and `coordinatorRef`
- **THEN** it is a root of its own Coordinator and its work unit is framed as coordination
- **AND** the member framing of its parent's `agents[]` entry does not apply to it

#### Scenario: A signal opens a root
- **WHEN** a signal opens a Coordinator's root and the first run is dispatched
- **THEN** the prompt names the signal and its source, says nothing of a checkout or a role file, and carries the profile's `systemPrompt`

#### Scenario: A member's result reaches the root
- **WHEN** a member's result is dispatched to its parent root
- **THEN** the prompt names the result and the `agents[]` entry it came from

#### Scenario: A person addresses the root
- **WHEN** a person's message on a bound channel is dispatched to a root
- **THEN** the prompt names the message and the channel it came from

#### Scenario: A member keeps its own framing
- **WHEN** a member with a repository is dispatched its task
- **THEN** its prompt is the task framing it receives today, checkout and role file included
