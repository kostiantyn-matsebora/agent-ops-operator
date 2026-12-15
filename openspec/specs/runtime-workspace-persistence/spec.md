# runtime-workspace-persistence Specification

## Purpose

What a runtime pod keeps on disk between runs: the agent's context by default,
and — where an `AgentRuntime` declares one — the repository checkout too.

The rule that shapes it is isolation: concurrent runtime pods never share a
checkout, so persistence is per conversation and the claim ROOT is never handed
to agent code.

## Requirements

### Requirement: Agent session persistence is the shipped default
The chart SHALL provision the runtime context volume by default, so that an
agent's accumulated context survives a runtime pod restart out of the box. An
operator SHALL be able to opt out explicitly for clusters without a suitable
provisioner, and the opt-out SHALL be documented alongside the symptom it
avoids.

The volume SHALL be named for what it holds. It holds a conversation's
accumulated context — the thing `runtimeContextId` is a handle into and
`contextStorage` promises continuity on — and SHALL therefore be called the
CONTEXT volume everywhere it is named. The retired name said where it was
mounted, not what it holds. That it happens to be the runtime process's `$HOME`
is a property of one runtime image, not what the volume is for.

The MOUNT PATH SHALL move with the name, to `/data/context`. An earlier reading
held it load-bearing because the reference runtime resolves `${HOME}/.claude/`
off it. Checked against a live volume, it is not: a claim's contents appear AT
the mount path, so the same volume mounted elsewhere shows the same bytes, and
the stored transcript directory is named for the WORKING DIRECTORY rather than
for `$HOME`.

Turning persistence off SHALL NOT be silent at the moment it costs something. A
run whose context is gone SHALL FAIL with an explicit reason rather than
answering without context, and that reason SHALL reach both the thread, for the
person waiting on it, AND the `Conversation`, for anyone asking later why the
agent does not remember. A warning that scrolls past in a chat surface is not a
record, and the runtime pod that emitted it has usually exited by the time the
question is asked.

#### Scenario: Fresh install persists context
- **WHEN** the chart is installed with no persistence values supplied
- **THEN** a claim is provisioned and it reaches every conversation whose route binds none, with no runtime-side and no pipeline-side value set

#### Scenario: Cluster without a suitable provisioner
- **WHEN** an operator disables context persistence
- **THEN** the install succeeds, runtime pods use ephemeral storage, and the documentation states that context dies with each pod

#### Scenario: Lost session is explained, not hidden
- **WHEN** a run is asked to continue a context whose stored state no longer exists
- **THEN** the run fails with an explicit reason instead of answering without context, the thread is told what happened and that a new conversation is the remedy, and the conversation records that it can no longer be continued

#### Scenario: The mount path moves and stored context still resolves
- **WHEN** a runtime pod is built after the rename
- **THEN** the context volume is mounted at the context path, `$HOME` names it, and a conversation created before the rename resumes its context because nothing inside the volume moved

#### Scenario: The checkout path stays put after its one move
- **WHEN** a runtime pod is rebuilt, or a later release ships, after the one move to `/workspace`
- **THEN** the workspace is at `/workspace` as before, because the stored transcript directory is named for it

#### Scenario: The workspace path is the new one
- **WHEN** a runtime pod is built after this change
- **THEN** the workspace is mounted at `/workspace` and the former `/data/workspace` is no longer mounted

#### Scenario: A conversation from before the move does not resume
- **WHEN** a conversation created before the move continues its context after the upgrade
- **THEN** its stored transcript is not found under the new working directory and the run fails with the lost-context reason

### Requirement: The workspace volume is declared on the wiring, not the runtime
The workspace volume SHALL be declared where the context volume is — on the
`Pipeline` — and `AgentRuntime` SHALL declare neither. When a route binds one,
its runtime pods SHALL mount `/workspace` from that claim, one
subdirectory per conversation. When none resolves, the workspace SHALL
remain ephemeral.

The workspace path moves to `/workspace` in the same release that removed
the former `/data/workspace`. The stored transcript directory is named for the working
directory, so the move strands every context stored under the old path. No
migration is provided, and an operator SHALL delete conversations before
upgrading. The path SHALL then stay `/workspace` — claude-code keys its stored
transcripts by working directory, and relocating it breaks resume. When the
workspace survives a restart, the init container leaves a completed clone
untouched, as `workspace-sync` specifies.

#### Scenario: Workspace claim is mounted
- **WHEN** a route resolves a workspace claim
- **THEN** runtime pods mount `/workspace` from that claim

#### Scenario: Absent declaration stays ephemeral
- **WHEN** neither the route nor the release supplies a workspace volume
- **THEN** runtime pods use ephemeral storage for the checkout, as before

### Requirement: A workspace subdirectory is named by the conversation's ID

Where a workspace claim is used, the subdirectory a conversation's runtime pod mounts SHALL be named by the conversation's `ID`, and SHALL NOT be named by its name.

A conversation created later under a reused name SHALL therefore mount a different subdirectory from the earlier one, and SHALL NOT find its files.

This requirement names the subdirectory only. Where the checkout is mounted, and what is inside the subdirectory, are specified elsewhere and are unaffected. `/workspace` (moved from the former `/data/workspace`) and any later workspace path keep their own requirements.

#### Scenario: A reused name gets a fresh directory

- **WHEN** a conversation is deleted and another is created under the same name against the same workspace claim
- **THEN** the second pod mounts a subdirectory named for its own `ID`, and the first conversation's tree is not visible in it

#### Scenario: A restart keeps the directory

- **WHEN** a runtime pod for an open conversation is deleted and recreated
- **THEN** the new pod mounts the subdirectory named for the same `ID`

### Requirement: Concurrent runtime pods never share one checkout, except a declared workspace share
When a workspace claim is used, each conversation SHALL receive its own
subdirectory within the claim, mounted so that no two runtime pods can observe
or modify each other's checkout. A shared working tree across concurrent agents
SHALL NOT be possible by configuration, with exactly one exception: a member
whose `Coordinator` entry declares `workspace: shared` mounts its workspace
owner's subdirectory (`member-workspace-sharing`).

The exception SHALL be declared on the Coordinator entry and nowhere else. No
chart value, `Pipeline` field, runtime setting or equality of two claim names
SHALL make two conversations share a subdirectory. The claim ROOT SHALL remain
unreachable to agent code, shared or not.

#### Scenario: Two conversations, two trees
- **WHEN** two conversations run concurrently against the same workspace claim
- **THEN** each pod sees only its own checkout and neither can read or write the other's

#### Scenario: Restart mid-conversation keeps the tree
- **WHEN** a runtime pod for a conversation is deleted and recreated while the conversation is still open
- **THEN** the new pod sees the same checkout, including work not yet committed

#### Scenario: Two Coordinators' members on one claim stay separate
- **WHEN** two members of different roots resolve the same workspace claim and neither entry declares `workspace: shared`
- **THEN** each sees only its own subdirectory

#### Scenario: A declared share is the only share
- **WHEN** a member's entry declares `workspace: shared`
- **THEN** it and its owner see the same subdirectory, and no third conversation does

#### Scenario: The claim root is still unreachable
- **WHEN** a member shares its owner's tree
- **THEN** its pod mounts only the owner's subdirectory, never the claim root

### Requirement: Workspace persistence is opt-in and provisioned by the chart
The chart SHALL expose a workspace persistence block that is disabled by
default and, when enabled, provisions a claim that reaches every conversation
whose route binds none, without the operator restating the claim name anywhere.
The default SHALL be off: a fresh checkout is cheap and always correct, whereas
a stale shared checkout is neither.

The chart SHALL support pointing at an existing claim instead of provisioning
one.

#### Scenario: Disabled by default
- **WHEN** the chart is installed with no workspace values supplied
- **THEN** no workspace claim is rendered and conversations use ephemeral storage for the checkout

#### Scenario: Enabling needs one value, not two
- **WHEN** an operator enables workspace persistence
- **THEN** the claim is provisioned and reaches conversations with no runtime-side and no pipeline-side claim name set

#### Scenario: Existing claim is honored
- **WHEN** an operator names an existing claim for the workspace
- **THEN** the chart provisions nothing and that claim is what conversations resolve to

### Requirement: Either volume can bind to storage the chart did not create
An operator SHALL be able to run either volume — context or workspace — against
storage provisioned outside the release, and SHALL be able to do so by values
alone.

Three forms SHALL be supported, and ALL THREE SHALL be available on BOTH
volumes. A capability offered on one volume and not the other is the
two-spellings-of-one-fact problem, not a smaller feature.

| Form | The operator supplies | The chart |
|---|---|---|
| existing claim | a claim they already created | renders no claim and references theirs |
| volume by name | the `PersistentVolume`'s name | renders a claim bound to it |
| volume by label | a selector matching one | renders a claim carrying that selector |

Binding to a pre-created volume SHALL be expressible. A claim that names or
selects a volume SHALL be able to decline dynamic provisioning, which requires
an EXPLICIT empty storage class in the rendered claim rather than an absent
field — an absent field is filled in by the cluster's default StorageClass,
which provisions a second volume and leaves the operator's untouched.

The storage class value SHALL follow the convention the wider Helm ecosystem
already uses, so that an operator who has configured any other chart's
persistence already knows this one:

| Value | Renders |
|---|---|
| undefined or empty | no field — the cluster's default provisioner |
| `-` | `storageClassName: ""` — no class, bind to a pre-created volume |
| a name | that class |

This SHALL be additive. The empty value SHALL keep the meaning it has today, so
that no existing install changes behaviour on upgrade.

The chart SHALL NOT render a `PersistentVolume`. A pre-created volume is by
definition not the release's to create, and a release that created one would own
the lifecycle of storage holding agent context it did not put there.

#### Scenario: A pre-created volume is actually bound
- **WHEN** an operator names a pre-created `PersistentVolume` and sets the storage class to the disabling value
- **THEN** the rendered claim carries that volume name and an explicit empty storage class, and it binds to that volume rather than provisioning a new one

#### Scenario: Empty is not the disabling value
- **WHEN** an operator leaves the storage class empty or unset
- **THEN** the rendered claim omits the field and the cluster's default StorageClass applies, exactly as before this change

#### Scenario: A volume is matched by label
- **WHEN** an operator supplies a label selector instead of a volume name
- **THEN** the rendered claim carries that selector and binds to a matching pre-created volume

#### Scenario: Both volumes offer the same forms
- **WHEN** either the context volume or the workspace volume is configured against pre-created storage
- **THEN** the same values are accepted with the same meaning, and every consumer of that volume follows the resulting claim name

#### Scenario: No PersistentVolume is rendered
- **WHEN** any combination of these values is rendered
- **THEN** the release contains no `PersistentVolume` object

### Requirement: The rename does not strand an install from its stored context
The context volume's rename SHALL NOT be able to silently separate an install
from the context it already has.

The retired `AgentRuntime` field SHALL be DELETED rather than aliased. A
one-release dual-read was considered and rejected: an alias is honest only where
a field was renamed IN PLACE, and this field's concept moved to a DIFFERENT CR,
so an alias would resolve to something that is not on that object at all.

The upgrade note SHALL therefore state plainly that a runtime still declaring
the retired field contributes no volume, and SHALL name where the declaration
moves to. Being told is recoverable; an alias that quietly resolves to nothing
is not.

The DEFAULT CLAIM NAME changes with the rename, and nothing copies a volume. An
upgrade that adopted the new name unremarked would provision a second, empty
claim, and every conversation in that install would answer without its context
while every signal reported success. The chart SHALL therefore FAIL THE RENDER
where it can detect that outcome, naming the one value that avoids it, rather
than proceeding on a guess. Failing an upgrade is recoverable in a way that a
silently emptied install is not.

The migration SHALL move no data. Naming the existing claim SHALL be sufficient
to keep it, and the existing claim SHALL survive leaving the rendered manifest.

The VALUES that configure the volume move with it, and a values file supplying
the retired ones SHALL FAIL the render naming where each went. Helm reports no
unread values key, so the alternative is silence — and the quiet case is the
costly one: an operator with no ReadWriteMany provisioner who declined the
volume gets it provisioned anyway, sitting `Pending`, with no runtime pod ever
scheduling behind it. This check SHALL NOT depend on reading the cluster, so
unlike the claim guard it also protects a GitOps install.

#### Scenario: A runtime declaring the retired field is not silently honoured
- **WHEN** an `AgentRuntime` declaring only the retired field is reconciled after the upgrade
- **THEN** it contributes no volume, and the upgrade note names the Pipeline field the declaration moves to

#### Scenario: An upgrade cannot silently move the volume
- **WHEN** an install holding a claim under the retired name is upgraded without stating which claim its context lives on
- **THEN** the render fails naming the value to set, and no new claim is created

#### Scenario: A retired values key is refused, not ignored
- **WHEN** a values file supplies one of the keys that moved
- **THEN** the render fails naming that key and where it moved to, whether or not the renderer can see a cluster

#### Scenario: Keeping the existing volume is one value
- **WHEN** the operator names their existing claim
- **THEN** the release references it, renders no claim of its own, the existing claim is not deleted, and no data is copied
