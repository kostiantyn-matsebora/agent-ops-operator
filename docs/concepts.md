# Concepts

The model behind the kinds, and how an agent's capabilities are resolved.
Field-by-field, every kind's single source of truth is its own
[spec page](crds/pipeline.md) under CRDs — this chapter says how the kinds
work together.

## The kinds

### AgentProfile

**Who the agent is and how it behaves.** Behaviour, never reach — the tools,
MCP servers and channels are the Pipeline's:

- **One or more git repositories** — `repositories[]`, each private OK, SSH
  key or HTTPS PAT via `secretRef`. `repository` stays as deprecated
  shorthand for a one-entry list.
- **Agent role file, named by location** — `agentFile: {repo, path}`, or
  `agent` naming `.claude/agents/<name>.md` (claude, claude-cli, ollama, pi)
  or `.github/agents/<name>.agent.md` (copilot) in the sole repository.
- **Credentials** as `env[]` with `valueFrom`.
- **Prompts and limits.**

**Carries no capabilities.** Tools and MCP servers come from the Pipeline
routing it ([below](#capabilities-are-wiring)).

**Not addressed directly.** Conversations address the Pipeline that originated
them.

### AgentRuntime

**What executes it.** The engine hosting the LLM agent — image, entrypoint,
idle TTL, storage volumes, service account (the agent's RBAC).

- **Any image speaking the [runtime contract](contracts/runtime.md)
  plugs in.** A claude-code runtime ships with the chart.
- **Resolution order**: the conversation's snapshot → `profile.runtimeRef`
  (deprecated) → CR named `default` → manager env. A `Pipeline` chooses it, and
  its choice is resolved into that snapshot at creation — see
  [Execution is wiring too](#execution-is-wiring-too).
- **The chart renders the `default` one for you**
  ([below](#the-substrate-runtime-and-globalagentopsruntime)).

**AN `AgentRuntime` DECLARES NO VOLUME.** Persistence is WIRING and it lives on
the `Pipeline` — see
[Persistence is wiring too](#persistence-is-wiring-too). The runtime keeps
`spec.contextStorage` alone, which is the one storage question only it can
answer: whether its BACKEND writes context to a disk at all.

The two volumes, and where each is mounted:

| volume | mounts at | release default | absent means |
|---|---|---|---|
| context | `/data/context` | **on** (`persistence.context.enabled`) | a conversation's accumulated context dies with the pod, so a resume finds nothing and answers without it |
| workspace | `/workspace` | **off** (`persistence.workspace.enabled`) | the repository checkout is re-cloned per pod |

**The volume is named for what it HOLDS**, and so is the path it mounts at. It
holds the context `runtimeContextId` is a handle into and `contextStorage`
promises continuity on. `$HOME` points at it because that is where the reference
image's backend writes.

**`/workspace` is the load-bearing path for the checkout.** The stored
transcript directory is named for the WORKING directory — `-workspace` — so
relocating it again would strand every stored context. It replaced
`/data/workspace` in the `multi-repo-workspace` change, with no migration —
see that change's `design.md` for why.

The context path was once believed load-bearing for the same reason, and is not.
A claim's contents appear AT the mount path, so the same volume mounted
elsewhere shows the same bytes.

**The asymmetry is the point.**

- Losing accumulated context silently costs conversational history.
- Losing a checkout costs a re-clone — cheap, and always correct. A stale shared
  checkout is neither.

Turn `workspace` on to keep uncommitted agent work across a pod restart
mid-conversation.

**Each conversation gets its own subdirectory** within the workspace claim,
mounted with a `subPath`. Concurrent runtime pods can never observe or modify
each other's tree.

**One declared exception.** A Coordinator entry marked `workspace: shared`
mounts its member on the workspace OWNER's subdirectory instead of its own.

The member gets no workspace-sync init container, no git credential and no
clone of its own. The owner's tree is already populated.

See [Coordinator](#coordinator) above, and `docs/security.md` for what
sharing does not control.

**The mount path itself does not move.** claude-code keys sessions by working
directory, which is why isolation is bought with `subPath` rather than with a
per-conversation path.

Both claims want `ReadWriteMany` once more than one runtime pod runs at a time.
Nothing reclaims a conversation's workspace directory after it is deleted.

#### Runtime images are generic

**A runtime differentiates by vendor backend and trust level, and nothing else.**

The reference image carries:

- **git and openssh-client** — so the agent can run git itself against its
  checkout. The `platform/workspace-sync` init container does the cloning
  now, not the runtime.
- **Generic shell utilities.**
- **No domain tooling.** Image `0.5.0` dropped the `kubectl` binary earlier
  versions shipped.

That is the same rule capabilities already follow. What an agent may reach is
wiring — `MCPConfig` servers and `MCPToolset` allowlists bound by a Pipeline.

A Kubernetes CLI in the vendor layer would be the same category error as
bundling an MCP server in it. It also removes a version pin that could skew against
whatever cluster the image happened to run near.

Practically: an agent reaches Kubernetes through the MCP tools its Pipeline
binds (the [Kubernetes integration](integrations/kubernetes.md) ships them). `Bash` no longer implies
cluster access. Binding `agentops-shell` is still useful for the workspace, it
just stops being a second door to the API.

**If you need a CLI in the runtime**, that is a supported path — `spec.image`
exists so the runtime is swappable. Derive one:

```dockerfile
FROM ghcr.io/kostiantyn-matsebora/agentops-runtime-claude:0.15.0
USER root
RUN curl -fsSL -o /usr/local/bin/kubectl https://dl.k8s.io/release/<ver>/bin/linux/amd64/kubectl \
 && chmod 0755 /usr/local/bin/kubectl
USER node
```

Point an `AgentRuntime` at it. The version pin becomes yours to own against your
cluster, which is the right place for it.

**Note what you are choosing.** That CLI authenticates as the runtime
ServiceAccount, so its reach is that SA's RBAC handed over whole. The MCP path
also has the server's own identity and the toolset allowlist.

How much the allowlist is worth depends on one thing, which the next section
states plainly.

### Conversation

**One incident or task.** A chat topic, an agent session, and a durable queue
of inputs (task / alert / reply / recurrence), executed strictly serially.

**The queue is the command processor's, not the record's.** A conversation is
one key of the `in.conversation` convoy queue. One input is in flight, in
order, and none is ever dropped.

**Where you read phase, thread and runtime live depends on the state-store
backend.** Under `kube`, `kubectl get conversations` shows them. Under the
default, `nats`, they live on the state server's own volumes instead — the
console reads them either way (see [Restart resilience](#restart-resilience)).

| Phase | Means |
|---|---|
| `Pending` | waiting for a capacity slot — nothing provisioned, see [Capacity](#capacity-how-many-run-at-once) |
| `Queued` | admitted, work waiting its turn |
| `Working` | a run in flight |
| `Idle` | nothing to do, pod may still exist |
| `Closed` | ended and inert, see [Ending a conversation](#ending-a-conversation) |

Three ways it ends or releases:

| Command | Does |
|---|---|
| `/close` in its thread | ends the conversation, archives every thread |
| `kubectl delete` | removes the object, archives every thread first |
| `/exit` in its thread | **not an ending** — [releases the runtime](#releasing-a-runtime-by-hand--exit) and keeps the conversation |

**The input queue is the command processor's convoy queue.**

| Concern | Where it lives |
|---|---|
| Waiting inputs | the `in.conversation` queue, keyed by the conversation name |
| One at a time, in order | the queue's convoy rule, never a lock on the record |
| Delivery to the pod | `GET /work` claims the conversation's own key |
| Settling | `POST /work/done` settles the claim |
| Current run | `status.inflight`: run id, dispatch time, task uid and claim token |
| Phase `Queued` and `Idle` | derived from the queue's count and the current run |
| Delete | purges the conversation's key and nothing else |

- **An input is never dropped.** The `conversation-inputs-on-convoy-queues` change's command-bus delta spec states these rules for the family:
  - It has no expiry.
  - It has no dead-letter drop.
  - Its ack wait is longer than the longest run the runtime permits, so a running input is never redelivered.
- **A held input is delayed, not pending.** An unavailable context fails the claim with a delay so it comes back.
- **One input is one run.** Consecutive inputs are no longer batched into one unit.
- **A `kube` installation needs a durable bus.** The `memory` bus loses inputs on a restart and is for tests and one replica.
- **`spec.inputs[]`, `status.processedInputIds` and `status.inflight.inputIds` are deprecated.** A migration sweep moves legacy inputs to the queue and the next release removes the fields.

`status.runs[]` records each completed run — **what it answered**, **what it was
asked**, and **who has been told**:

- **`inputs[]`** holds the messages the run consumed: text, arrival time, origin
  surface, sender. It is what makes a conversation's whole timeline readable
  from status once the queue has settled them.
- **`delivered[]`** names the bound channels whose thread already carries the
  reply.
- **`deliveryTracked`** marks a run recorded by a manager that maintains those
  markers.

Together they make the reply derivable rather than queue-resident — see
[Restart resilience](#restart-resilience). Both are materialized state. Nothing
sets them by hand.

`status.threads[]` records one binding per bound channel, and each binding
carries **how far that channel has read it**:

- **`readAt`** — the point in the conversation's activity the thread has been
  seen up to.
- **`readTracked`** — marks a binding created after read reporting existed.

See [Read state](#read-state-per-thread) below.

`spec.pipelineRef` names the Pipeline that **originated** the conversation. It
is **provenance, never wiring**: written once at creation, and read for exactly
two things — scoping conversation reuse, and attribution in displays.

What a conversation RUNS with keeps coming from the materialized fields beside
it (`profileRef`, `channelRefs`, `toolsets`, `mcpConfigs`). Editing or deleting
the Pipeline still cannot re-wire a conversation already running.

**It exists because [sources are shareable](#sharing-a-source).** Two Pipelines
listing one source both open a conversation per signal, and those conversations
carry the same `correlationId`.

Without the ref, the second Pipeline's next signal would be absorbed by the
first Pipeline's conversation and run under the wrong profile with the wrong
tools. It also replaces attribution-by-inference, which
went blank exactly when two Pipelines wired identically.

**Conversations created before this field have no ref, and nothing backfills
one.** Such a conversation stays reusable only while exactly one Ready Pipeline
serves its source — the state it was created in. It is left alone once a second
joins.

**A conversation a `Coordinator` invokes carries `spec.causedBy` instead** —
the same shape of provenance, naming its PARENT one hop up rather than the
wiring object that started it. See [Coordinated
agents](#coordinated-agents).

**The object `Name` is a deterministic word-chain, never a random
suffix.** `metadata.generateName` is not used, so `kubectl get conversations`
reads as content instead of `member-h6jv7`. The word-chain's source:

| Creation path | Word source |
|---|---|
| A signal-originated root (`alert`, `job`, `chat`, `task` kind) | the same title text as `spec.title` |
| A chat command (`/<pipeline> <task>`) | the addressed pipeline's name |
| A Coordinator member | the invoked `agents[]` entry's name |

A repeat for the same base name gets the next integer suffix
(`alert-node-down-ns-2`, `-3`, …). The manager finds it by listing
conversations carrying the matching `agentops.dev/name-base` label, never by
guessing names one at a time.

Conversations created before this change keep their existing names. Nothing
backfills a `name-base` label onto them.

### ConversationInput

**Out-of-line payloads** — full alert JSON — so Conversation objects stay small
in etcd.

### Channel

**A chat surface**, split in two parts:

- **Implementation-agnostic metadata** — `adapter`, `credentialsSecretRef`
  (this surface's transport credentials by *name*).
- **An opaque `config`** only the serving channel implementation interprets,
  schema-less by design.

It describes WHERE output goes, never how it is sent. **Carries no wiring** —
its default profile comes from the Pipeline referencing it.

### ChannelAdapter

**A channel implementation, nothing more.** A container image implementing the
adapter contract, plugged in as a CR whose **name is the type key** — Channels
select it with `spec.adapter: <adapter name>`, so one adapter per implementation
holds by construction.

The reconciler:

- **Deploys and owns the workload** — zero-RBAC SA, no SA token, and
  `replicas 1` + `Recreate` when `singleton`.
- **Injects a derived per-adapter contract token.**
- **Projects every served Channel's credential Secret** into the pod,
  kubelet-resolved. Nothing reads Secrets through the API.

**All configuration lives on the served Channels** — connectivity, credentials,
opaque `config`. The adapter CR carries none.

Publishing a new channel type (Slack, Teams, …) is an image plus one CR, with
zero operator or chart changes. `channels/telegram/` is the reference.

`spec.echoesOwnMessages` is the one thing the implementation declares about its
BEHAVIOUR, and it is interface metadata rather than configuration: does this
transport show a person the message they just typed on it?

- **Default `true`** — every chat app.
- **`false`** on a viewer that renders only what it is sent. The manager then
  delivers that surface its own users' messages — see
  [How a message travels](#how-a-message-travels).

### SignalSource

**An ingest lane**, split like `Channel`:

- **Implementation-agnostic metadata** — `adapter`, `cooldownHours`,
  `credentialsSecretRef`.
- **An opaque `config`** only the serving signal implementation interprets.

**Carries no wiring.** A Ready Pipeline must list it (`Wired` condition).
Sources no Pipeline lists drop signals with an explicit reason.

**A source is shareable.** Several Pipelines may list one, the `Wired` condition
names them all, and a signal opens a conversation on each — see
[Sharing a source](#sharing-a-source).

**Correlation is the sender's job, not the manager's.** Every signal carries
`initiationId` — minted where the sender's own aggregation already happens, or
propagated verbatim on a round trip.

The manager only compares it for equality. An open conversation whose
`correlationId` matches gets the signal as a recurrence, resuming the
session. It parses no label and owns no grouping policy of its own.

**A conversation has three identifiers.**

| Identifier | Is |
|---|---|
| `Name` | the readable word-chain, the store key and the pod name. Unique only among live records |
| `ID` | the system identity, backend-minted at create and new for every life of a `Name`. Held by the workspace subpath, the pod label and op ids |
| `correlationId` | the signal's adopted `initiationId`. Many conversations can share one, so it is never the identity |

**Every signal type is adapter-served** — the manager hosts no signal
transports.

`status.cooldown[]` records `initiationId` suppression for this source, as
`{initiationId, at}` per admitted signal, pruned past `cooldownHours` and
bounded.

- **The in-memory map is the hot path, this is the record.** It is read on first
  use per source after a restart, so a restart mid-incident does not re-open
  conversations for signals still inside their window. The consumer checks and
  spends it atomically per source.
- **Only an admitted `initiationId` writes.** A suppressed re-delivery — the
  high-volume case cooldown exists for — writes nothing.

**`spec.attributeFilters` narrows which signals this source admits** —
requirements shaped like a Kubernetes `matchExpressions` entry, evaluated
against the signal's `labels`. The filter grammar, the shipped adapters'
label vocabulary and `spec.logFiltered` are the
[SignalSource spec page](crds/signal-source.md)'s.

**Signal labels are opaque context, carried onto the conversation and its
topic descriptor** — never a correlation key. What an adapter emits shapes
display, not routing.

**A `severity` LABEL is unrelated to the normalized signal's own
`severity` FIELD.** A posted signal may additionally carry a `severity`
field, one of exactly `critical`, `error`, `warning`, `info`.

`POST /signal/inbound` validates it and refuses an unmapped value. Absent
means unrated, the only state a signal carried before this field existed.

It is stored the same two places `labels` already is: once on the
conversation's `SignalProvenance` at creation, and again on each
`ConversationInput` that carries one. A later recurrence never rewrites
the provenance.

No shipped adapter populates it. `signals/k8s-events` and `signals/ha` keep
writing their own `severity` **label**, part of the vocabulary the
[SignalSource spec page](crds/signal-source.md) lists, exactly as before.

**Suppression is the adapter's job, and is distinct from correlation.** It
decides whether a signal is emitted at all — see
[kubernetes](integrations/kubernetes.md#tune-what-reaches-you).

### Signal

**The durable record of one published message, and its routing.**
`/signal/inbound` accepts, then processes: it validates, applies
`attributeFilters`, and durably enqueues one `ingest-signal` task per
admitted signal, then acknowledges with `202`.

The `in.signal` consumer creates the `Signal` afterwards. Any replica may
run it, since `in.signal` is bus-backed.

A separate consumer, on the leader, routes it once the `Signal` exists.
Publish looks up no claimant, spends no cooldown and checks no capacity, so
consumption can later be paused without stopping ingest.

**One `Signal` per message, never merged.** A repeat of an `initiationId` is
its own `Signal`. The `Conversation` already accumulates an `initiationId`:
its id is that value, and later messages join its input queue.

**`spec.signalId` makes publish idempotent.** An adapter may send a
per-message `signalId`, stable across a re-send of that message and
distinct from the shared `initiationId`.

The `Signal` is named from `(source, signalId)`, so a duplicate create is
acknowledged and written nowhere. This holds in every phase until the TTL
deletes the `Signal`.

A message with no `signalId` gets a generated name and no dedup, and
cooldown and equality reuse resolve its re-send instead.

**The consumer decides, in order:**

1. An addressed chat message (`/<pipeline> <task>`) takes the named target
   as its one claimant, with no claim, `Ready` or cooldown check.
2. Otherwise the claimants are the source's Ready Pipelines and
   Coordinators. None drops it (`unclaimed`). A chat message with several
   drops (`ambiguous`).
3. Cooldown is checked and spent, atomically per source (`cooldown`).
4. A chat message at a full backlog drops (`capacity`). A machine signal
   stays `Routing` and waits.
5. A chat message whose `agentops.dev/channel` label names no existing
   `Channel` drops (`unaddressable`), since there is nowhere to answer.
6. The claimants are snapshotted and each is routed.

A chat message dropped for `unclaimed`, `ambiguous` or `capacity` has its
surface told. The notice stays fire-and-forget, the `Signal` keeps the
fact.

**The consumer is a pool on the leader.** `SIGNAL_CONSUMER_CONCURRENCY`
(chart `signalConsumerConcurrency`, default `4`) sets its size. One consumer
holds a `Signal` at a time. Messages sharing a `(source, initiationId)` are
processed one after another in arrival order, and different keys in
parallel.

A leader change needs no recovery step: the new leader resumes every
non-terminal `Signal`, and routing is idempotent, so a redo neither
duplicates a conversation nor an input.

**`status.claimants[]` is the per-claimant routing workflow**, snapshotted
once at first processing. A re-wire of who serves the source never reaches an
in-flight signal's fan-out.

| State | Means |
|---|---|
| `Routing` | not yet terminal: never attempted, or owed a retry |
| `Routed` | terminal. Carries the conversation it routed to |
| `Failed` | terminal. Retry deadline passed, or evicted after fan-out |
| `Skipped` | terminal. The snapshotted claimant no longer exists |

Retries touch only non-terminal claimants, bounded by
`SIGNAL_RETRY_DEADLINE` (chart `signalRetryDeadline`, default `1h`). Past it
an exhausted claimant flips to `Failed`, so a signal never sits
`PartiallyRouted` forever.

**`status.phase` is a roll-up, recomputed on every status write and never
authored on its own:**

| Phase | Means |
|---|---|
| `Pending` | no claimant has routed yet and nothing has dropped it, including a machine signal waiting on conversation capacity |
| `Routed` | every claimant terminal, at least one `Routed` |
| `PartiallyRouted` | at least one `Routed`, at least one still `Routing` |
| `Dropped` | terminal before any claimant was snapshotted. `status.reason` is one of `unclaimed`, `ambiguous`, `cooldown`, `capacity`, `unaddressable`, `overflow`, `exhausted` |
| `Failed` | every claimant terminal, none `Routed`. Surfaced as loudly as the unwired drop |

The write that makes a phase terminal also records `completedAt`,
`consumedBy` (the leader's identity) and `consumedAt`. `attempts` and
`firstAttemptAt` track the passes.

**Bounds keep the object count flat, all by the leader's housekeeping.** A
per-source cap on non-terminal `Signal`s, `MAX_SIGNALS_PER_SOURCE` (chart
`maxSignalsPerSource`, default `200`), evicts the OLDEST: `Dropped` (reason
`overflow`) before fan-out, its non-terminal claimants `Failed` after.

**Finished `Signal`s expire on a per-phase TTL**, measured from
`status.completedAt`.

- The write that makes a phase terminal also stamps the expiry on the record.
- The manager's store sweep removes the `Signal` once it has passed.
- No timer or requeue is held in memory.
- Under `kube` the expiry is an annotation, and an expired `Signal` already reads as absent before the sweep.

| Phase | Chart value | Default |
|---|---|---|
| `Routed` | `signalTtlRouted` | `8h` |
| `Dropped` | `signalTtlDropped` | `4h` |
| `Failed` | `signalTtlFailed` | `72h` |

`Failed` outlives the rest because "nobody got it" is the record an operator
investigates.

**Who may write.** The manager holds full CRUD on the kind. Every other
component, the console included, holds at most `get`, `list` and `watch`.

**Released with its `SignalSource`.** Deleting the source makes the manager
release it.

- Every `Signal` of that source, from any phase, is removed.
- The source's cooldown window is removed too.
- Its receipt counters are kept, since under `kube` they live on the source object, which release does not touch.
- The signals and the window are both removed through the state store.
- This replaces the owner-reference cascade the `Signal` carried before, so it holds under any backend.
- One narrow race remains. A source recreated under the same name within microseconds of the deletion can lose the signals it received in that gap, because the source reconciler releases by name only and passes no source identity.

### SignalAdapter

**A signal implementation, nothing more.** The inbound-only sibling of
`ChannelAdapter`: an image implementing the
[signal adapter specification](contracts/signal-adapter.md), plugged in as a
CR whose **name is the type key** SignalSources select via `spec.adapter`.

Same posture as `ChannelAdapter` — owned workload, zero-RBAC SA, singleton,
derived name-scoped token, credential projection.

**Webhook-receiving implementations declare `spec.port`.** The reconciler then
also owns a Service `agentops-signal-<name>` and injects `LISTEN_ADDR`, so
enabling the adapter is a complete appliance.

A new signal kind (PagerDuty, email, k8s events, …) is an image plus one CR.
`signals/cron/` is the reference.

#### `servedBy` — two identities, one pod

A SignalAdapter declares **exactly one of**:

| Field | Means |
|---|---|
| `spec.image` | it runs its own workload |
| `spec.servedBy: {kind: ChannelAdapter, name: <adapter>}` | another adapter's pod already holds the process, and this CR exists only to give it a signal identity |

The API enforces the either/or, so neither a CR declaring both nor one declaring
neither reaches a controller.

When `servedBy` is set:

- **No Deployment, Service or ServiceAccount is created** — and any the
  reconciler used to own are deleted. OwnerRef GC will not remove them, the
  owner is still there, and a leftover Deployment is exactly the second pod this
  mode exists to prevent.
- **It reports `Ready=True` with reason `ServedBy`.** An adapter with nothing to
  become available must not read as a fault on every dashboard.
- **A `servedBy` naming a workload that does not exist reports
  `Ready=False/ServingAdapterMissing`** and names it. Otherwise the adapter would
  sit Ready while nothing held its token, and its sources would look `Served`
  while nothing served them.
- **The named ChannelAdapter's reconciler injects `SIGNAL_ADAPTER_NAME` and
  `SIGNAL_ADAPTER_TOKEN`** into its pod, derived exactly as always
  (`HMAC(master, "signal-adapter:"+name)`) — stateless, nothing minted or
  stored. Clearing the link removes them.

A single env var is the whole mechanism.

**The console is the one shipped case.** `SignalAdapter/console` is `servedBy`
`ChannelAdapter/console`, and that adapter's workload is the **console
backend**, one of the console's two containers. The other, the frontend, is a
chart workload that holds no adapter identity at all. See
[the console](console.md#what-it-is-structurally).

**The identities share a process, never a scope.** The two derivation contexts
differ, and each surface still validates only against its own CRD list, so a
channel token remains a stranger to `/signal/*` and vice versa.

`SignalSource.status.Served` resolves identically either way — the serving
relationship is what matters, not where the process lives.

**When to use it.** When one implementation is genuinely both a *surface* and an
*originator*: it carries conversations on threads AND starts them from a general
surface.

That is the shape of every chat transport — Telegram needs three pods today
precisely because one adapter could not be both.

**The alternative is worse.** Two adapter CRs with images means an idle pod
whose only job is to make a source `Served`.

This repo already paid for that shape once, when `gateway-telegram` was an
adapter with a signal-free `SignalSource` purely to carry a credential, which
then sat at `Wired=False`.

**What makes `servedBy` legitimate** is that an externally-served source
**originates real conversations for a Pipeline that claims it**.

### Interface metadata: `configSchema`, `credentialKeys`, `externals`

Both adapter kinds may declare three facts about their IMPLEMENTATION. None of
them is configuration, and none grants anything.

| Field | Declares | Read by |
|---|---|---|
| `spec.configSchema` | a JSON Schema for the `config` of the Channels or SignalSources it serves | the reconciler, which reports `SchemaValid` and, on each served CR, an advisory `ConfigValid` — see [contracts](contracts/channel-adapter.md#discovering-what-config-needs) |
| `spec.credentialKeys[]` | the Secret keys it expects in a served CR's `credentialsSecretRef` | people. The manager reads no Secrets, so it can never verify them |
| `spec.externals[]` | each system outside the install the implementation faces, as a `name` and a `kind` | the console's topology, which draws each one beside the adapter, verbatim |

**`externals[].kind` is a closed set**, enforced by the API server — the
three values and each field's meaning are the
[ChannelAdapter](crds/channel-adapter.md) and
[SignalAdapter](crds/signal-adapter.md) spec pages'. `name` is the system
as a reader knows it, unique within the list.

**`externals` is metadata only, and nothing verifies it.**

#### `spec.stateAccess`: the one field that grants something

Both adapter kinds may also declare `spec.stateAccess` (default `false`).
Unlike the three above, this one is not metadata — it is a grant.

Setting it `true` lets that adapter's own derived token open the manager's
[state read surface](contracts.md#the-state-read-surface), `/state/*`.
Silence grants nothing. The console's own `ChannelAdapter` carries it, which
is how it reads Conversations and Signals with no Kubernetes RBAC on either
kind.

- **It grants nothing.** No RBAC, no network policy and no credential follows
  from declaring the Kubernetes API. What an adapter may do is still granted
  by the chart against the account it names.
- **The manager reads no config to check it.** A wrong declaration draws a
  wrong picture, which is why the bundles declare their own externals beside
  the adapters they ship, reviewed together.
- **Declaring none is a normal answer.** The adapter draws with no external,
  and nothing else about it changes.

### Pipeline

**The wiring, for one agent.** N `signalSourceRefs` × M `channelRefs` + one
`profileRef`, plus the agent's **capabilities** (`toolsets` / `mcpConfigs`,
see [below](#capabilities-are-wiring)) and its **execution** (`runtimeRef` /
`serviceAccountName`, see [below](#execution-is-wiring-too)).

A `Coordinator` (below) declares the same `AgentCapabilitySpec` fields for its OWN coordinating
agent, inline on itself, and an `AgentCapability` declares them standalone.
A Pipeline is where an ordinary, single-agent route declares them inline.

**It is reached two ways and no others**:

- A signal posted to a source it LISTS.
- A chat command NAMING it on a wired surface.

There is no HTTP form that names a Pipeline.

What the wiring produces:

- **Every referenced source's signals become conversations mirrored on all
  referenced channels.**
- **Conversations started from any referenced channel are mirrored everywhere
  too.** Each channel gets its own thread.
- **The manager fans agent replies and acks out to all of them.**
- **A user message on one surface is delivered to every other bound channel** as
  attributed text.

**Wiring lives only in a Pipeline or a Coordinator.** Sources route nothing
until a Ready one of either lists them.

**Sources are shareable, exactly as channels are** — see
[Sharing a source](#sharing-a-source).

**Name a Pipeline for its PURPOSE, never for the channel it answers on.** One
chat surface carries many jobs.

**No chart bundle ships a Pipeline.** Wiring spans bundles, so the chart
declares it once at the top, under `pipelines:`.

#### Sharing a source

**Listing a `SignalSource` means "I watch this", not "I own this".** Any number
of Ready Pipelines may list one, of any signal kind. None of them reports a
conflict or loses `Ready`. Whether two agents watch one thing is the adopter's
decision.

**A signal admitted on a source served by N Ready Pipelines opens N
conversations — one per Pipeline**, each with that Pipeline's own profile,
channels and capabilities. Two agents investigating one alert from two angles is
a configuration, not a fault.

**Per-source policy is evaluated once, before the fan-out.** The consumer
passes an `initiationId` through cooldown once and then delivers it to every
server, so the first Pipeline cannot spend the window and starve the rest.

The counters keep the two apart:

| Counter | Counts |
|---|---|
| `receivedTotal` | signals received |
| ingest response `queued` | signals accepted, each its own `ingest-signal` task |
| a `Signal`'s `status.claimants[]` | one per server |

**The `Wired` condition names every serving Pipeline, and that count is what to
read.** It is how many conversations one signal will open, and — on a chat
source — whether a bare message is unambiguous.

**Chat is the one lane that does not fan out.** A person asked one question on
one surface and is owed one answer, and unlike an alert they can say which
Pipeline they meant.

| Message on a chat source | Ready Pipelines serving it | What happens |
|---|---|---|
| unaddressed | exactly one | routes to that Pipeline |
| unaddressed | several | opens nothing. The surface is answered with the Pipelines available and the `/<pipeline> <task>` form |
| unaddressed | none | drops with the `Wired=False` reason |
| **addressed** | any number | resolves by name, unaffected by the count |
| a thread reply | any number | never travels this path at all |

**That distinction comes from the arriving signal's `kind`**, which the consumer
already holds. Nothing on a `SignalSource` or a `SignalAdapter` declares "this
is a chat source", and no reconciler decides it.

#### The addressed form is one segment

`/<pipeline> <task>`. Everything after the name is the task, colons included.

There was a `/<pipeline>:<agent>` form that picked an agent definition inside
the profile's repository. **It is removed.**

A Pipeline names one profile and a profile names one agent. The agent is
therefore already decided by the wiring, the same way the toolsets and MCP
servers are.

Letting whoever typed the message pick a different one is the shape this CRD
exists to prevent, and the same reason [no HTTP form names a
Pipeline](#pipeline).

`Conversation.spec.inputs[].agent` carried that override. It is **deprecated**:
nothing writes it, and the migration sweep carries it onto the queued message
for one release so an input stored before the upgrade still reaches the agent
it was parsed with.

### AgentCapability

**A named capability, declared once.** A Pipeline or a Coordinator references
it with `capabilityRef` instead of inlining the same six fields — profile,
runtime, identity, toolsets, MCP configs and persistence, each row of which
is the [AgentCapability spec page](crds/agent-capability.md)'s.

- **It carries no wiring.** No signal sources and no channels, so one nothing
  references is inert.
- **It may declare its own `repositories`, `agentFile` and `workingDir`.** A
  non-empty list REPLACES the profile's, never merges — see
  [AgentProfile](#agentprofile).
- **A `workspace: shared` member may name `workingDir` alone.** The field is
  defined in [Coordinator](#coordinator). It resolves
  against the workspace owner's repositories, and the `invoke` is refused when
  the owner checks out fewer than two or does not include it.
- **`maxTurnsPerRun` bounds one run.** A run is one signal or one message, so a
  conversation a person keeps answering gets a fresh count each time. It is a
  hard ceiling: the run stops, fails and says why. The conversation snapshots
  it as `spec.turnLimit`, and a coordinator's member takes the lower of it and
  `limits.maxMemberTurns`. It differs from the profile's `maxTurns`, which only
  some runtimes honour.
- **`Ready` reports whether every reference it names resolves.**
- **Precedence and snapshots are the Pipeline's.** The conversation freezes the
  resolved runtime, account and claims at creation.

### Coordinator

**A coordinating agent.** Its own conversation reads what started it and
invokes named members from `spec.agents[]`.

- **It reconciles like a Pipeline.** Wiring validation only, and `Ready`
  reports whether its capability and every entry resolve.
- **It claims sources with `signalSourceRefs`**, shareable exactly as a
  Pipeline's are.
- **Each `agents[]` entry names ONE of `capabilityRef` or `coordinatorRef`.**
  The second nests: the member is that Coordinator's own root. Every
  entry's `description` is required and capped at 2048 bytes.
- **Each entry also states `workspace` and `repoContext`, both optional.**
  See [`crds/coordinator.md`](crds/coordinator.md) for the field reference.

  | Field | Default | Other value |
  |---|---|---|
  | `workspace` | `own` — the member resolves its own workspace claim | `shared` — mounts the workspace OWNER's claim and `subPath` instead |
  | `repoContext` | `load` — the runtime loads the checkout's repository context as today | `omit` — the runtime loads none of it |

  The **workspace owner** is the conversation whose subdirectory a `shared`
  member mounts. It is resolved once, at the member's creation, by walking
  `causedBy` to the first non-sharing conversation — never re-walked afterward.
- **A `shared` entry may narrow what it mounts, with `repos` or `subPath`.**
  Both are optional, mutually exclusive, and only valid alongside
  `workspace: shared`.

  | Field | Mounts |
  |---|---|
  | `repos` | one sibling mount per name, each at `/workspace/<name>`, from the owner's own `repositories[]` |
  | `subPath` | the owner tree's one named sub-directory, still at `/workspace` |
  | neither | the owner's whole tree, unchanged from before this selector existed |

  A `repos` name the owner did not check out, or a `workingDir` outside the
  selection, fails the Coordinator's `Ready` condition, naming the entry. A
  relative, `..`-free `subPath` is a reconcile-time check, not a CRD
  admission rule — an unbounded `agents[]` makes a per-item CEL string rule
  too costly for the API server's budget.
- **It declares its own capability inline**, the same `AgentCapabilitySpec`
  fields as a Pipeline: `profileRef`, `runtimeRef`, `serviceAccountName`,
  `toolsets`, `mcpConfigs` and `persistence`.
- **`spec.limits` bounds the tree**: `maxAgents`, `maxTurns` and `deadline`,
  enforced per level and never pooled across nesting.
- **`channelRefs` are reached only by escalation.** A member binds no channel
  at creation.
- **Its conversation reaches the verbs through the aops MCP server.** The
  Coordinator's capability must bind the `agentops-coordinate` toolset and the aops
  `MCPConfig`, and nothing else grants them.
- **The chart may render one for you.** Under
  `global.agentops.wiringMode: coordinator`, one chart-rendered Coordinator
  claims every enabled bundle's source and lists each bundle's
  `AgentCapability` in `agents[]` — see
  [Deployment posture](#deployment-posture-globalagentopswiringmode) below.

### MCPConfig

**Reusable MCP server sets**, bound per wiring.

- A hand-written `mcp.json` is supported via `configMapRef` / `secretRef`, and
  must be bound alone.
- Secret values via `valueFrom` compile to env placeholders — **the manager
  never reads agent secrets**.

### MCPToolset

**A named, reusable list of tool patterns** (`spec.tools`) — MCP namespaces like
`mcp__victorialogs__*`, or built-in tool names like `Bash`.

- **It defines no servers.** That stays `MCPConfig`'s job.
- **It has no status.** The patterns are opaque strings passed to the runtime.
- **Pipelines bind it** to grant a route its tools.

The chart ships the built-in vocabulary as three risk-split toolsets.

### ControlPlaneProbe

**Disposable scaffolding, to be replaced, not extended.** It carries no
real-world meaning — a bare key/value pair, no status subresource — and
exists solely to prove the `/control-plane/*` HTTP surface end to end
(`docs/contracts.md`) before any real resident depends on it.

- **The manager's Role holds full CRUD on it.** Every other component's own
  Role stays read-only (`get`/`list`/`watch`), or holds nothing, if it needs
  the kind at all. This is the pattern every future resident of
  `/control-plane/*` follows, not a one-off for this kind.
- **Deleted or renamed**, never grown in place, once a real first resident is
  proposed.

### Icons

**Every domain-entity kind draws one icon**, stated as a reference string in
one of four forms:

| Form | Example | Drawn from |
|---|---|---|
| `aops:<name>` | `aops:kubernetes` | the built-in set, shipped inside each drawing surface |
| `<set>:<name>` | `mdi:kubernetes` | a public icon set, fetched and stored once by the manager, then served from that stored copy |
| an `http`/`https` URL | `https://example.org/logo.svg` | the URL, fetched and stored once by the manager, then served from that stored copy |
| an emoji or text | `🔎` | the string itself |

A browser never reaches a third party for either the second or the third
form — a public icon set or a URL. See
[security](security.md#threat-model) for the fetch's own bounds — the address classes
it refuses, its size cap and its timeout.

`spec.icon` is optional on `Pipeline`, `Coordinator`, `AgentCapability`,
`AgentProfile`, `AgentRuntime`, `Channel`, `ChannelAdapter`, `SignalSource`,
`SignalAdapter`, `MCPToolset` and `MCPConfig`. An object with no declared icon
wears its kind's default.

`Conversation` and `Signal` carry no field. Each inherits the resolved icon of
what originated it, live. It falls back to its own kind's default once the
originator is gone.

The manager publishes the declared string verbatim and resolves no default.
Each drawing surface resolves `declared ?? kindDefault(kind)` on its own.

#### The built-in set

The built-in `aops:` set is this closed list. Every drawing surface that draws
`aops:` references carries every name in it.

| Group | Names |
|---|---|
| Kind defaults | `pipeline`, `coordinator`, `agent-capability`, `agent-profile`, `agent-runtime`, `channel`, `channel-adapter`, `signal-source`, `signal-adapter`, `signal`, `conversation`, `mcp-toolset`, `mcp-config` |
| Existing | `kubernetes`, `observe`, `operate`, `alert`, `home`, `chat`, `user`, `agent`, `system`, `workload` |
| Generic, for chart objects | `schedule`, `webhook`, `events`, `send`, `pulse`, `search`, `terminal`, `tools` |
| Product marks | `k8s-mark`, `home-assistant-mark`, `prometheus-mark`, `alertmanager-mark`, `pulse-mark`, `telegram-mark`, `claude-mark`, `pi-mark`, `ollama-mark`, `copilot-mark`, `agent-ops-mark` — one per product a shipped object represents, hand-redrawn in the console's own style. NEVER a copy of `docs/assets/img/logos/`'s unaltered vendor files. See `platform/console/ui/src/icons/builtin.ts`'s header comment for provenance and the nominative-use statement each one stands in for |
| Chart object identities | one name per object the chart itself ships — never a kind default, never shared with another shipped object. Each is its product's mark plus a role badge, so a reader sees the product first and the role second. `platform/console/ui/src/icons/builtin.ts`'s own closed list names every one |

#### Kind defaults

Thirteen kinds have a default icon. The default is part of this contract, and
is never a surface's own choice. Each authored kind's own spec page states it by name.

`Signal` and `Conversation` are runtime records with no `spec.icon`. Their pages state none, and a surface draws their kind default.

| Kind | Spec page |
|---|---|
| `Pipeline` | [spec page](crds/pipeline.md) |
| `Coordinator` | [spec page](crds/coordinator.md) |
| `AgentCapability` | [spec page](crds/agent-capability.md) |
| `AgentProfile` | [spec page](crds/agent-profile.md) |
| `AgentRuntime` | [spec page](crds/agent-runtime.md) |
| `Channel` | [spec page](crds/channel.md) |
| `ChannelAdapter` | [spec page](crds/channel-adapter.md) |
| `SignalSource` | [spec page](crds/signal-source.md) |
| `SignalAdapter` | [spec page](crds/signal-adapter.md) |
| `Signal` | [spec page](crds/signal.md) |
| `Conversation` | [spec page](crds/conversation.md) |
| `MCPToolset` | [spec page](crds/mcp-toolset.md) |
| `MCPConfig` | [spec page](crds/mcp-config.md) |

`ConversationInput` and `ControlPlaneProbe` have no default. No surface shows
either.

This list is copied by hand from `platform/console/ui/src/icons/builtin.ts`,
the source of truth. `icon-set-check.py` verifies the console, Telegram and
the site's CSS against it — never this page.

## The substrate: the runtime DEFAULTS and the FLOOR

**The parent chart contributes the substrate, bundles contribute domain.**

What every runtime inherits — image, credential shape, idle TTL, node placement,
resources, egress posture, and the identity a route inherits — is a release-wide
fact.

It is the same whether a conversation started from a Prometheus alert, a cluster
Event or a person typing on Telegram.

**A BUNDLE MAY SHIP A RUNTIME.** Two do: `pi` and `claude` are subcharts, both on
by default, and `pi` is flagged as the default runtime. An install using another
vendor turns them off, or hands the default back with `pi.default=false`.

What no bundle renders is the DEFAULTS or the FLOOR — defaults differing per
bundle would be one fact in as many places as there are vendors.

A floor a bundle could render would make "a route naming nothing holds
nothing" a claim no single file checks.

### Two blocks, and the rule separating them

| Block | Holds |
|---|---|
| `global.agentops.runtimeDefaults` | what EVERY runtime inherits — a COMPLETE, working configuration |
| `runtimes:` | the runtimes that EXIST, each stating only what DIFFERS |

```yaml
global:
  agentops:
    runtimeDefaults:
      image: ghcr.io/kostiantyn-matsebora/agentops-runtime-claude:0.15.0
      contextStorage: volume      # does this backend use a disk at all
      idleTtlMinutes: 1
      nodeSelector: {}
      resources:                  # WRITTEN OUT, not {}
        requests: {cpu: 100m, memory: 256Mi}
        limits:   {cpu: "1",  memory: 1536Mi}
      serviceAccountName: agentops-runtime    # the FLOOR, bound to nothing
      allowPodExecution: false
      egressMediation:
        enabled: true             # ON by default
      credentialsSecret:
        name: agentops-claude
        key: oauthToken
        envName: CLAUDE_CODE_OAUTH_TOKEN
        token: ""                 # supplied = the chart CREATES the Secret

runtimes: []                      # the `claude` bundle ships `claude`; `default` is its copy
```

**THE DEFAULTS ARE SUFFICIENT.** A runtime declaring nothing but a name renders
and works. The model credential is the only value with no defensible default,
and therefore the only thing an install must supply.

- **`resources` is stated, not empty.** The numbers existed either way, compiled
  into the operator where no operator could read or tune them. The first sign of
  one being wrong is an evicted conversation.
- **`default` is the name a Pipeline declaring no `runtimeRef` resolves to.**
  Nothing guarantees one exists — a runtime may come from a bundle you turned
  off — so **the render FAILS** when nothing answers to it while a route still
  needs it, naming both. The check reads no cluster, so a GitOps render is
  protected too.
- **A second VENDOR is an entry in `runtimes:`**, stating only its difference.
- **A second TRUST LEVEL is not a second runtime.** Name a different account on
  the Pipeline instead — see [Execution is wiring too](#execution-is-wiring-too).
- **The rendered `AgentRuntime` carries NO volume.** The release-wide claims
  reach a conversation as the manager's bootstrap default. A route that wants
  its own says so on its `Pipeline` — see
  [Persistence is wiring too](#persistence-is-wiring-too).
- **`idleTtlMinutes` is written out, never omitted.**
  `AgentRuntime.spec.idleTtlMinutes` carries a CRD default of `10`, so an
  omitted field is stored as `10` and the manager prefers any non-zero spec
  value over its own setting. Omitting it looks right in the manifest and is
  wrong in the stored object.
- **The credential is release-managed or yours.** With `token` set the chart
  creates the Secret. Empty, the `AgentRuntime` references it by name and the
  post-install notes say so — the kubelet resolves that reference, so an
  unsatisfied one shows up as `CreateContainerConfigError` on the runtime pod
  and nowhere else.

**Why `global.`, and it is a forcing rather than tidiness.** A subchart reads no
parent scope but this one, and two things need these values from in there:

1. **`allowPodExecution` is read by a PARENT helper the `kubernetes` bundle
   CALLS** to build its MCP server's RBAC. Named templates are global in Helm,
   but inside a call made from a subchart only `.Values.global` resolves. Move
   that read and the MCP server's write rules silently lose their gate — which
   is the other half of the same wall.
2. **A bundle-shipped runtime has no other scope to inherit from.**

### Permissions are OPT-IN, and the default is nothing

**THERE IS NO PRESET POSTURE.** The account a `Pipeline` naming no
`serviceAccountName` inherits holds NO Kubernetes permissions, and the chart
refuses to bind anything to it. No setting widens that.

An install wanting more DECLARES an account and NAMES it on the routes that need
it:

```yaml
rbac:
  runtime:
    serviceAccounts:
      - name: agentops-runtime-acting
        clusterRoles: []      # your own rules, created and bound
        bindClusterRoles: []  # existing ClusterRoles to bind
        namespaced: []        # Roles in other namespaces

pipelines:
  - name: k8s-ops
    serviceAccountName: agentops-runtime-acting
```

| the entry states | the account holds |
|---|---|
| nothing | nothing — created, bound to nothing, a named subject for an audit |
| `clusterRoles` | exactly the rules you wrote, in a ClusterRole this chart creates and binds |
| `bindClusterRoles` | whatever the ClusterRoles you named already grant |
| `namespaced` | your rules, as Roles in the namespaces you list |

**THERE IS NO MODE, AT EITHER LEVEL.** A release-wide `rbacMode` was deleted
first, and the per-account one was deleted with it — a mode name is a grant
nobody reviewed, and declaring the account rather than defaulting it does
not make the word readable.

`agentops.runtimeReadRules` / `runtimeWriteRules` in the chart are what those
modes expanded to, and are the copyable starting point.

**AN ACCOUNT EXISTS ONLY WHERE SOMETHING IS BOUND TO IT OR SOMETHING
AUTHENTICATES AS IT.** A bundle renders a route's account only where it also
grants that route something. A workload that mounts no token names none.

Four accounts once existed bound to nothing, indistinguishable from the
floor while adding four names to every audit of who holds what.

**A named posture nobody declared is a grant nobody reviewed.** A
release-wide permission MODE used to render an account from one value, and
its name described a state the runtime was in.

That is what it once meant, and the reading that caused the incident it
was reverted for. It is deleted, with no alias.

**NO BINDING USES A BUILT-IN ROLE** — not `cluster-admin` under `full`, not
`view` under `readonly`. Every grant is a role this chart writes out, so an
operator can read it without resolving an aggregated role.

**No role this chart renders carries any verb on `secrets`**, or a wildcard that
would reach one, or `escalate` / `bind` on RBAC.

An agent has a shell. `--allowedTools` configures a **cooperating** agent, while
a ServiceAccount binding is what an uncooperative one actually has. The manager
holds no `secrets` verbs either — the component running untrusted model output
must not out-rank the one orchestrating it.

### Two accounts, and the second is the useful half

`serviceAccountName` in the defaults names the account every unnamed route
INHERITS, and it is a **REFERENCE this chart does not create**.

Naming is not creating, which is the posture adapters already have — and
it is what makes reusing an account you already own possible at all, since
creating it would collide on Helm's ownership check.

| Account | Created by | Is |
|---|---|---|
| `agentops-runtime` | ALWAYS, the chart | bound to nothing |
| whatever `serviceAccountName` names | **you** | the default a Pipeline inherits |

**The floor is rendered whatever the default is**, and that is the useful half.
On an install whose inherited default carries rights, naming `agentops-runtime`
on ONE Pipeline is the only way to take that route back to nothing.

### The grant is cluster-wide, and why that is safe

**Every rule applies in every namespace, including the operator's own.** There
is no namespace list to maintain, and a namespace created tomorrow is covered
the moment it exists.

**What keeps that from exposing anything is omission, not scope:**

- **`agentops.dev` is never granted, in any rule.** RBAC is deny-by-default, so
  Conversations, Pipelines and profiles are unreadable wherever an agent looks.
- **`secrets` is never granted either.**
- **`clusterroles` is not readable** — that listing is a map of every identity
  in the install and which one is worth attacking.
- **No component logs message content**, so the pod logs an agent can read carry
  no conversation text.

What an agent gains in the namespace its pod runs in is pod names and specs
(credentials are `valueFrom` references, not values), Services, events and the
compiled MCP ConfigMaps.

**In a split release that is the conversations namespace.** The control
namespace, where the manager and adapters run, is not
where the agent's RBAC reaches. It holds none of those objects by default. See
[Where things run](#where-things-run-the-control-and-conversations-namespaces).

{: .ao-callout}
> **On a route naming a `full` account it can also restart or delete those
> pods** — the manager and the adapters included. An agent can disrupt its own
> supervisor.

**Namespaced Roles were tried and reverted.** RBAC cannot express "everywhere
except", so bounding an agent meant an allow-list: one binding per namespace
per account, 224 objects on a 28-namespace cluster, and every new namespace
invisible until someone edited values and redeployed.

The maintenance was worse than the exposure it bought.

### `allowPodExecution` — the Secret boundary

{: .ao-callout}
> **No `secrets` verb is not the same as cannot read Secrets.** The **kubelet**
> resolves a Secret when it builds a pod. An agent that can create a pod
> mounting one — or exec into a pod that already has one — reads the value
> having never asked the API server. `secrets: get` is never evaluated.

`global.agentops.runtimeDefaults.allowPodExecution` is **off by default**, and
it is what makes the no-Secrets rule true rather than merely written down.

**BOTH WALLS MOVE TOGETHER.** It gates the acting rules bound to an account you
declare AND the `kubernetes` bundle's MCP server role, through one shared
helper — because an agent reaches the cluster THROUGH that server, so fixing one
wall leaves the hole one indirection along.

**And the agent is told, either way.** Neither wall shows in its tool list,
so the `kubernetes` bundle's `k8s-engineer` role always ends with a posture
paragraph naming which side of the gate it's on.

Off, a pod-template edit is declined with the reason rather than attempted
and reported as an RBAC refusal. On, it names `pods_exec` as the way into a
workload with no tool of its own.

Wording: `kubernetes.profile.podExecutionWithheldPrompt` /
`podExecutionAllowedPrompt`.

| | Off | On |
|---|---|---|
| create a pod, exec into one | no | yes |
| create or patch a Deployment, Job, StatefulSet, DaemonSet | no | yes |
| scale, delete, evict, cordon | yes | yes |
| create or edit ConfigMaps, Services, Ingresses, PDBs, HPAs | yes | yes |
| **read any Secret in the cluster** | **no** | **yes, unavoidably** |

**It gates every write that produces or enters a pod**, not just
`pods: create`.

Creating a Job or a Deployment writes a pod spec that can mount a Secret.
Patching one edits that spec. Gating the obvious verb alone would be a flag that
reads as a boundary and is not one.

**With it off an agent is still a real operator.** It reads what it is scoped
to, scales, restarts, evicts, cordons, deletes workloads and edits config.

What it loses is the ability to run new code — which on Kubernetes is the same
capability as reading a Secret.

**What the roles grant** is in [installation](installation.md#what-the-roles-grant),
along with how to add a grant they omit.

**Empty resolving two ways is deliberate.**

- Defaulting to `readonly` would silently bind cluster `view` to the runtime SA
  of every existing install on upgrade, for a chart whose stated posture is
  least privilege.
- Defaulting to `none` would break the promise that demo mode is one flag and a
  working, cluster-reading agent.

**`full` is never selected by any default or inferred path.**

`rbac.runtime.{clusterRoles,bindClusterRoles,namespaced}` are **additive** to
the mode — targeted grants on top of a canned posture, named
`<runtime-sa>-<entry>`.

**The mode is also the source `kubernetes`'s MCP server derives from.** `full`
yields a write-capable server under a `full` ServiceAccount, everything else a
read-only server under a `readonly` one.

Widening the agent therefore widens the MCP path unless you say otherwise — see
[kubernetes](integrations/kubernetes.md#may-it-act) for the
override that recovers the separation.

## Where things run: the control and conversations namespaces

A release resolves two namespaces, not one:

| Namespace | Holds | Set by |
|---|---|---|
| control | the manager, every wiring/identity CR, the state store, adapters, the console (backend and frontend), every MCP server | `.Release.Namespace` |
| conversations | runtime pods and what they run as, mount or resolve | `global.agentops.conversationNamespace` |

Equal values are the single-namespace layout — the same deployment this chart
shipped before, with two names resolving to one. **An object moves to
conversations if a runtime pod runs as it, mounts it, or resolves it.**

**So does conversation-scoped state. Nothing else moves:**

| Object | Namespace |
|---|---|
| runtime pod `agentops-conv-<name>`, its MCP ConfigMap `agentops-mcp-conv-<name>` | conversations |
| `Conversation`, `ConversationInput` (`kube` state backend only) | conversations |
| every `rbac.runtime.serviceAccounts` entry and bundle route account | conversations |
| every persistence claim, chart-rendered or manager-created | conversations |
| the housekeeping and context-probe CronJobs | conversations |
| the floor account `agentops-runtime`, bound to nothing | both |
| the manager, its Service, Lease and control-namespace Role (it holds a second Role in conversations) | control |
| the nodes ClusterRole (cluster-scoped, so no namespace) | none |
| every wiring and identity CR, `Signal` and the rest of the state store | control |
| NATS, adapters, the gateway, the console (backend and frontend), every MCP server | control |

No manager HTTP surface carries a namespace — see [contracts](contracts.md).

{: .ao-callout}
> **A Secret or ConfigMap a runtime pod resolves must
> exist in the conversations namespace, placed by you.** The manager never
> reads a Secret through the API, so it cannot copy one there. It names what
> a conversation's pod will need on the conversation's own conditions
> instead, derived from the referencing CRs alone.

RBAC splits the same way, into two manager Roles:

| Role | Namespace | Covers |
|---|---|---|
| control | control | wiring, `signals`, adapter workloads, leases, a read on every pod in the control namespace |
| conversations | conversations | pods, configmaps, events, `conversations`/`conversationinputs`, PVC `get`/`list`/`watch`/`create` — never `delete`, `update` or `patch` |

Equal namespaces render as one Role, the exact union a pre-split release had.
No ClusterRole is added for the manager.

See [installation](installation.md) for `conversationNamespace` /
`createConversationNamespace` and the upgrade from a single-namespace
release, which the release that ships the split documents.

## Capabilities are wiring

An `AgentProfile` is an identity — repositories, agent role, prompts, env, limits.
It declares **no tools and no MCP servers**.

### `outputFormat` — how the agent SPEAKS

The one profile field that shapes output rather than capability. **Required, and
with no default:**

```yaml
kind: AgentProfile
spec:
  outputFormat: blocks    # or: none
```

| Value | Means |
|---|---|
| `blocks` | the shared output-format specification is appended to the prompt — the block grammar, the fold, the markdown subset, and a default set of sections |
| `none` | nothing is appended, and the profile's own prompt owns formatting |

**There is no default, because both candidates are wrong.** `none` leaves output
unformatted unless the author wrote a format into the prompt. `blocks` shapes
output by something the author never asked for. So the author declares it, and a
profile omitting the field is refused.

**It grants nothing.** Tools and MCP servers are identical either way — they
come from the Pipeline and never from here.

**It gates the PROMPT, never the PARSE.** Surfaces parse whatever they are
given:

| profile | agent emits | reader gets |
|---|---|---|
| `blocks` | the grammar | title, sections, a fold |
| `none` | the grammar anyway | the same — the parse does not ask |
| either | plain prose | one block, rendered as agent output always has been |

**That decoupling is what makes the field safe.** A switch that moved the parser
too could be configured into a state where the model emits tags nothing is
looking for, and the reader would see the tags.

**It does not gate the operator's own prompt content.** Text stating that the
printed answer is the deliverable is a fact about the system rather than a
preference, and is injected whatever this says.

See [contracts/channel-adapter.md](contracts/channel-adapter.md#the-body-grammar)
for the grammar itself.

What an agent may *do* comes from the `Pipeline` routing its conversation, which
is the only place capabilities live:

```yaml
kind: Pipeline
spec:
  profileRef: {name: ha-engineer}
  mcpConfigs: {refs: [{name: vm-logs}, {name: vm-metrics}]}   # which SERVERS
  toolsets:   {refs: [{name: vm-observability}]}              # which TOOLS
```

**Both halves matter and are independent.** `mcpConfigs` without matching
`toolsets` entries yields servers the agent has no permission to call, and vice
versa.

**Refs are applied in order.** Tool lists concatenate with dedup. MCP server
keys are overlaid, with the later ref winning a collision.

### `toolsets.mode` — what the route composes against

The `toolsets` stanza carries a `mode`, and the thing it composes against is the
**agent's own definition**: the `tools:` frontmatter of the resolved agent
file — `agentFile: {repo, path}`, or `agent` naming
`.claude/agents/<agent>.md` (claude, claude-cli, ollama, pi) or
`.github/agents/<agent>.agent.md` (copilot) in the sole repository.

The composition rule is the same on every runtime.

**Not the profile** — the profile carries no capabilities at all.

```yaml
  toolsets:
    mode: merge        # default: the route ADDS to what the agent declares
    refs: [{name: agentops-shell}]
```

| mode | allowlist the runtime passes |
|------|------------------------------|
| `merge` (default) | the agent's declared tools **∪** the route's, deduped, the agent's keeping their position |
| `overwrite` | the route's tools alone — the agent's declaration does not apply here |

**`merge` is the default because it is additive.** Granting a toolset extends
the agent rather than silently stripping what it declared for itself.

An agent definition that declares no `tools:`, or a profile with no
repositories resolved, contributes nothing, so `merge` degrades to the route's
tools alone.

**The composition happens in the runtime, not the manager** — the runtime pod
is the only place the repository is checked out. The manager resolves the
route's half and states the mode. `allowedTools` on the work unit is that
half, not the final answer.

#### Who the allowlist actually binds

**`--allowedTools` is applied by the CLI in the runtime pod, beside the agent.**
The MCP server has never heard of an `MCPToolset`.

So the allowlist configures a **cooperating** agent. An agent that can run
commands — `agentops-shell` is bound on ordinary routes — can open a socket to a
bound MCP server and call anything that server registers.

What bounds it then is the server's own ServiceAccount, and nothing else.

> **The toolset is a boundary only where something enforces it outside the
> agent.** Otherwise it is configuration the agent may decline.

That is what `AgentRuntime.spec.egressMediation` is for. It redirects the
agent's traffic through a proxy in its own pod, which enforces the bound
toolsets on MCP calls — so the same decision applies to an agent that does not
cooperate.

It is off by default, and [`docs/installation.md`](installation.md) covers what
enabling it requires.

**A conversation reports what mediation actually covers** on its
`EgressMediated` condition. An endpoint the proxy cannot read — an `https` MCP
URL, or a hand-written `mcp.json` — is named there rather than passed off as
enforced.

**`mcpConfigs` has no mode, deliberately.** An agent definition has no field
that declares an MCP *server* — servers reach a run only through the compiled
`mcp.json`.

There is nothing on the other side to compose against, so the two values would
do the same thing.

The chart ships the built-in tool vocabulary as `MCPToolset` CRs, split by risk
(`global.builtinToolsets`):

| Toolset | Tools |
|---|---|
| `agentops-observe` | `Read`, `Grep`, `Glob` |
| `agentops-shell` | `Bash` |
| `agentops-edit` | `Edit`, `Write` |
| `agentops-websearch` | `WebSearch` |

One profile can therefore serve a route that observes and a route that executes,
with no profile edit and no cloning.

**A task addresses a SOURCE, and the Pipelines listing it answer.**

Programmatic work is an ordinary signal:

```json
POST /signal/inbound
{"source":"...","signals":[{"initiationId":"...","kind":"task","payload":"..."}]}
```

- **Every Ready Pipeline listing that source originates a conversation**,
  supplying the profile, the mirrored channel set, and the capabilities.
- **A source two Pipelines list produces two conversations**, exactly as it does
  for an alert.
- **There is no endpoint that names a Pipeline and no profile-addressed form.** A
  caller picking its own wiring is what this model exists to prevent, and a
  request naming only a profile would have no wiring and therefore nothing to
  grant.
- **A posted task's correlation is the caller's own job**, exactly like any
  other signal. A one-shot caller mints a fresh `initiationId` per request, so
  each post is its own conversation by default.

**Capabilities are declared, never inferred.** A Pipeline that declares no
`toolsets` gives its conversations none — no default, no inheritance, and no
warning.

An agent that may do nothing is a configuration an operator is entitled to
choose. The corollary is that every Pipeline you write declares what
its route may do, including the ones the chart ships.

Two more rules worth knowing:

- **Refs are snapshotted onto the conversation at creation, content is not.**
  Editing a toolset or fixing a server URL reaches conversations already running
  under it — resolution happens per work unit, with no pod restart. Re-wiring a
  pipeline affects only new conversations.
- **A hand-written `mcp.json` cannot be composed.** `MCPConfig` supports
  `configMapRef` / `secretRef` as an escape hatch, but such a config is
  exclusive: binding it alongside another fails with a visible condition rather
  than mounting one side and dropping the other.

Conversations that bind `mcpConfigs` compile into their own ConfigMap
(`agentops-mcp-conv-<conversation>`, garbage-collected with the conversation).

## Execution is wiring too

**A Pipeline also selects WHAT RUNS its conversations and UNDER WHOSE
IDENTITY.** Two optional fields, beside the capability stanzas:

| Field | Selects | Absent |
|---|---|---|
| `spec.runtimeRef` | the `AgentRuntime` | the one named `default` |
| `spec.serviceAccountName` | the identity that runtime executes under | the **floor** account, which holds no RBAC at all |

**Silence means no power.** A route that names no account can do nothing in the
cluster. It reaches only what its toolsets and MCP servers give it — declared on
the same object that could have named an account.

{: .ao-callout}
> **This is a deliberate break.** A Pipeline used to inherit whatever the
> release granted. Three of four routes in the reference install held
> pod-delete and node-patch because nobody typed a field, and two of them
> reached no Kubernetes API at all.

**Capabilities and execution identity are the same decision.** One says which
tools may be called. The other says with whose credentials. Split across two
objects, no single object states an agent's power and no single reviewer can
approve it.

### One runtime image, two trust levels

```yaml
pipelines:
  - name: k8s-observe
    profile: k8s-engineer
    toolsets: [agentops-observe, k8s-observability]
    # names no account: the floor, so no cluster power at all
  - name: k8s-operate
    profile: k8s-engineer
    toolsets: [agentops-observe, k8s-observability, k8s-admin, agentops-websearch]
    serviceAccountName: agentops-runtime-acting
```

Both routes run the same image. They differ in what they may call and in what
their credentials permit.

**Before this, the account had nowhere to live but the `AgentRuntime`**, so a
second trust level meant a second runtime CR identical but for one field.

**Where accounts come from:**

| Account | Rendered by |
|---|---|
| the floor | the parent chart, always, bound to nothing |
| any account you DECLARE | the parent, from `rbac.runtime.serviceAccounts` |
| one per bundle route | that bundle — it is the only scope that knows what its routes do |
| anything else | you, outside this chart — naming one is a reference, never a creation |

**A bundle renders the accounts its own routes need.** `kubernetes` renders one
per route, `home-assistant` renders two with no Kubernetes RBAC at all — neither of
its routes touches the Kubernetes API — and `telegram` renders none,
because it ships no Pipeline.

**The substrate stays the parent's.** No bundle renders an `AgentRuntime`, a
model credential, a context volume or the floor account.

### Naming an account does not create one

- **No reconciler creates a ServiceAccount.**
- **`Ready` does not check that one exists.** That would need an API read the
  manager holds no RBAC for, granted to produce a warning.
- **A name nothing backs fails at pod admission**, naming the account.

A dangling `runtimeRef` **does** report `Ready=False`. The manager already reads
that kind.

### Resolution order, stated

| | Chain |
|---|---|
| runtime | conversation snapshot → `profile.runtimeRef` (deprecated) → `AgentRuntime/default` → manager env |
| identity | conversation snapshot → the resolved runtime's `serviceAccountName` → **the floor account** |

**The Pipeline is in neither chain, and that is the guarantee.** Its choice is
resolved into the conversation at creation, so nothing reads a Pipeline at
dispatch time.

**Editing a Pipeline never moves a conversation already running onto a different
identity.** That would be a privilege change applied to work in progress.

### What the snapshot freezes, and what it does not

- **The RUNTIME NAME is frozen, resolved.** A conversation created while its
  Pipeline named none keeps the one it actually ran on.
- **The SERVICE ACCOUNT is frozen only where the PIPELINE named one.** The
  runtime's own account is that runtime's CONTENT, so correcting a mistyped one
  reaches conversations already created.
- **THE CLAIMS ARE FROZEN, RESOLVED**, like the runtime and unlike the account.
  There is no runtime CONTENT below them to heal from — an `AgentRuntime`
  declares neither volume.
- **The `AgentRuntime`'s image and idle TTL are re-read at every pod build**,
  exactly as a toolset's contents are.

Conversations created before these fields carry none, and nothing backfills
them.

### `AgentProfile.spec.runtimeRef` is deprecated

**It moved to the Pipeline and is read for ONE release**, below the Pipeline's
own field.

- **A profile applied before the upgrade keeps working.**
- **Setting both is harmless and the Pipeline wins**, so adopting the new model
  needs no profile edit.
- **An install relying on it must move the ref to every Pipeline routing to that
  profile** before the next major.

It moved because an `AgentRuntime` carries the ServiceAccount an agent runs as.
A profile choosing one chose the agent's power in the cluster — and a profile is
prompts, a repo ref and limits, while a Pipeline already grants tools.

## Persistence is wiring too

**A Pipeline also declares WHERE its conversations keep their state**, in
`spec.persistence`, with an independent binding for each volume.

It sits beside `runtimeRef` and `serviceAccountName` for the reason those are
there: a runtime is an ENGINE — an image and its pod-level defaults — and where
a route persists is the route's decision.

**An `AgentRuntime` declares neither volume.** It keeps `spec.contextStorage`
alone, which is the one storage question only it can answer: whether its
BACKEND writes context to a disk at all.

A runtime keeping context at a vendor API needs no volume and must not be
given one. **The split is BACKEND SHAPE against PLACEMENT.**

### A binding names a claim or a volume, and that decides who creates what

**A pod can mount only a CLAIM, never a `PersistentVolume`** — so naming a
volume requires that something render the claim on it, and which thing follows
from where the binding was declared:

| Set where | Who renders the claim | The conversation gets |
|---|---|---|
| Pipeline, `claimName` | nobody — it exists | that claim |
| Pipeline, `volumeName` | **the manager** | the claim it created |
| chart, `existingClaim` | nobody | it, for routes binding neither |
| chart, `volumeName` | **the chart** | same |
| chart, neither, persistence on | **the chart**, as the release default | same |
| persistence off | nobody | EPHEMERAL — unless a route binds its own |

**Naming both is refused by the API server**, not by a reconciler later. They
decide who creates the claim, so both is two answers rather than a preference.

{: .ao-callout}
> **This is the one place naming a resource creates it.** Everywhere else in
> agent-ops a name is a reference and nothing is provisioned from it. The
> manager gains `persistentvolumeclaims` **get/list/watch/create** — and
> deliberately **no `delete`, `update` or `patch`**.
>
> **A claim the manager creates carries no ownerRef on the Pipeline.** Deleting
> a route must never delete the accumulated context of the conversations it
> started: storage is the one thing here whose loss cannot be repaired by
> reconciling again. Guarded twice — the absent ownerRef, and the absent verb.

### The chain, and the runtime is in no part of it

```
pipeline.spec.persistence.<volume>  ->  the chart's release default  ->  ephemeral
```

**A route binding its own volume keeps it even where release-wide persistence is
off**, because that operator has said where this route's state goes.

**Where the chart configures none, conversations run ephemeral** and record from
their first run that they cannot be continued — a configuration, not a fault.
See [Continuity](#continuity-is-promised-only-where-it-is-possible).

### Two routes, one runtime, two volumes

```yaml
pipelines:
  - name: k8s-ops
    profile: k8s-engineer
    contextClaim: k8s-ops-context      # a claim that already exists
  - name: ha-ops
    profile: ha-engineer
    contextVolume: pv-ha-context       # a PersistentVolume; the manager
                                       # renders agentops-ha-ops-context on it
```

Both routes run the same `AgentRuntime`. **Before this, a second volume meant a
second runtime CR identical but for one field** — the same failure that once
made a second trust level need a clone.

### Pointing at storage the chart did not create

Three forms, all three on BOTH volumes, at BOTH levels:

| Form | You supply | What renders the claim |
|---|---|---|
| existing claim | `existingClaim` (chart) / `contextClaim` (route) | nothing — yours already exists |
| volume by name | `volumeName` (chart) / `contextVolume` (route) | the chart, or the manager |
| volume by label | `selector` (chart) | the chart |

**Binding to a pre-created volume needs an EXPLICIT empty storage class.** An
absent field is filled in by admission from the cluster's default StorageClass,
which provisions a second volume and leaves yours untouched.

At chart level that spelling is `storageClassName: "-"`, the convention
prometheus-community and Bitnami already use:

| Value | Renders |
|---|---|
| undefined or empty | no field — the cluster's default provisioner |
| `-` | `storageClassName: ""` — no class, bind to a pre-created volume |
| a name | that class |

{: .ao-callout}
> **`-` is for a STATICALLY created volume, and a retained one is different.** A
> `PersistentVolume` that was DYNAMICALLY PROVISIONED keeps its
> `storageClassName` forever. A claim asking for `""` against it is refused —
> `VolumeMismatch: storageClassName does not match` — and sits `Pending`,
> looking exactly like a missing provisioner. Read the class off the PV and name
> THAT.

**The chart renders no `PersistentVolume`, in any form.** A pre-created volume
is by definition not the release's to create, and a release that created one
would own the lifecycle of storage holding agent context it did not put there.

## Coordinated agents

**A `Coordinator`'s own conversation can cause the manager to open more
conversations.** Each one — a MEMBER — gets its own capability, its own
identity and its own pod.

**This is composition, not a subagent inside one pod.** Every step can hold
less power than the one before it.

### Provenance: `causedBy` and `coordinatorRef`

| Field | Names | Resolves |
|---|---|---|
| `spec.causedBy.parent` | the PARENT conversation, one hop — never the tree's uncaused root | nothing |
| `spec.causedBy.entry` | the `agents[]` entry the parent invoked | nothing |
| `spec.coordinatorRef` | the Coordinator this conversation is itself the ROOT of | nothing beyond identifying it |

Both are written once at creation and never change.

**A conversation may carry both.** A member invoked through a
`coordinatorRef` entry is simultaneously a MEMBER of its own parent and the
ROOT of its own members — nesting has no depth limit.

**Walking to the uncaused root means following `causedBy` one hop at a
time.** No field names the root directly, so a viewer or a budget check
follows the chain rather than reading it as already resolved.

**Reuse is scoped by `causedBy`, at one hop.** Two uncaused conversations with
one `correlationId` stay two conversations. Two members invoked by the same
parent through the same entry, with one `correlationId`, attach to the same
conversation.

### The loop: invoke, result, close

A Coordinator's conversation reaches the objects its `agents[]` lists through
the [aops MCP server](contracts.md#the-aops-mcp-server-contract) — never by
name, and never anything its own `agents[]` does not list.

| Step | What happens |
|---|---|
| `invoke(agent, task)` | creates or attaches to a member, returns its name at once — never waits for a result |
| the member runs | strictly serially, exactly as any conversation does |
| `/work/done` on the member | its result is appended as an **input on the PARENT** — the one `causedBy` names, one hop |
| the parent's next run | includes that input, attributed to the member's entry name |

**A member binds no channel at creation.** Its inputs and results reach no
surface directly — only its UNCAUSED root's own bound channels ever show a
human anything, whether that root's agent escalates or not (see below).

**A conversation never receives its own output as input.** An addressed reply
(a chat signal naming its conversation's `conversationId`) whose origin
channel is its own target conversation drops as `self_input`, before it
reaches the Router (see [the signal adapter
contract](contracts/signal-adapter.md)).

**A member reporting after its parent is `Closed` is dropped.** No input is
appended, and the result stays on the member's own record.

### Every root turn ends in a move

**A turn is one run of a Coordinator root, and it must end in a move.** The
model decides which move. The manager only refuses a turn that ended
undecided.

| A move is | Not a move |
|---|---|
| `invoke`, `escalate` or `close`, accepted by the manager | any read: `list_agents`, `read`, `get_tree`, `list_conversations`, `get_conversation`, `list_open_roots` |

**The manager's own handlers are the evidence.** An accepted verb marks the
caller's inflight run (`status.inflight.moved`). A refused verb marks nothing.
A runtime's report is never consulted.

| A succeeded root run that | The manager does |
|---|---|
| marked a move | nothing |
| consumed a person's message | nothing, the text is the answer |
| made no move on a root that already escalated | nothing, the root waits on a person and is never handed back |
| made no move and answered no person, first time | appends ONE corrective input, origin `manager` |
| made no move and consumed only that corrective input | escalates the root with a digest |

**A Coordinator never closes a conversation a person started.** `close` on
the caller's own root is refused when a person opened it, by an addressed
`/<pipeline> <task>` or a chat message.

That person ends it with `/close`. A root an alert or a job opened may
still close itself.

**A person's message is a `channel` input, or any input recording the surface
it was typed on.** A chat signal is the second case. An alert, a job tick and a
posted task record no surface.

**Any other input between two misses resets the count.** A failed run, a
closed root and a plain member are never judged. A corrective turn spends
`maxTurns` like any other.

**The corrective input carries origin `{kind: manager, name: move-per-turn}`.**
It is recorded on `status.runs[].inputs[]` and delivered to the root's bound
threads like any input, attributed to the manager. It is never a person's
message.

**A root's work unit is framed as coordination.** The prompt names the input,
who it came from, and the delivery section. It says nothing of a checkout or a
role file. The profile's `systemPrompt` is still appended, so instructions and
guardrails stay the adopter's.

**A cascading close closes descendants first.** A failure mid-walk leaves an
open, reachable root over a partly closed subtree, and a repeated close
resumes.

A closed conversation can no longer `invoke`, so nothing is created under it
once its close lands.

### Escalation: a decision posted into a thread already open

**An uncaused root's channels bind at creation, unconditionally** — the same
moment a Pipeline's own `channelRefs` bind, and whether or not its agent ever
calls `escalate`. Any open coordinator root is reachable by a human from the
start.

This replaced an earlier design where a Coordinator's `channelRefs` bound
nothing until `escalate(message)` ran. That design is gone: an unescalated
root used to run unseen, and now it does not.

| Caller | `escalate` does |
|---|---|
| the uncaused root (no `causedBy`) | posts `message` as the digest into every already-bound channel's thread, and stamps `status.escalatedAt` |
| a nested member (carries `causedBy`) | opens **no** thread — closes itself with `message` as `closeReason` and result, landing on its own parent as an ordinary member-result input |

**The bubble repeats for a member.** A parent receiving that report may
itself be nested, and calling `escalate` again closes it the same way, one
hop up, until a call reaches the uncaused root — where it posts into the
already-open thread rather than closing anything.

**A second call is a no-op.** `status.escalatedAt` is set once. A later
`escalate` on the same root replays no digest.

**The root was already an ordinary multi-channel conversation, and stays
one.** A person's reply is an input, delivered to every other bound channel
as usual. Nothing about delivery changes at the moment of escalation, because
nothing was ever fenced on it.

**Close and drop record why.** `status.closeReason` is stamped beside
`closedAt`. The MCP `close` verb requires one. `/close` from a surface does
not set one. A root closed without ever escalating stays listed with its
reason — see the [console's incident view](console-guide.md).

### Budget: three edges, evaluated per Coordinator level

Every conversation that is itself a Coordinator's root — uncaused or nested —
snapshots its OWN `spec.limits` into `status.budget` and enforces them
independently of any ancestor's. **Nesting never pools a budget across
levels.**

| Limit | Bounds | Enforced |
|---|---|---|
| `maxAgents` | distinct agents this conversation may invoke over its lifetime. Re-tasking an existing member does not count. Never reset | the `invoke` verb, before creating another member |
| `maxTurns` | this conversation's own completed runs since its last root input | after each of its own runs is recorded |
| `deadline` | time since its last root input, until the root has escalated | the reconciler, on a requeue at the deadline |
| `maxMemberTurns` | model turns one member may take for one task it is handed | the member's runtime, mid-run |
| `maxParallelMembers` | members working at once | the `invoke` verb, before creating or re-tasking an idle member |

**A limit left unset is unlimited.** The chart-rendered Coordinator states
`maxAgents: 10`, `maxTurns: 10`, `maxMemberTurns: 10`, `maxParallelMembers: 5`
and `deadline: 2h` by default
(`coordinator.limits`). A hand-written Coordinator carries only what it states.

`maxMemberTurns` and `maxParallelMembers` are not like the first three.
Neither closes the conversation.

- **`maxMemberTurns`** is snapshotted onto each member as `spec.turnLimit`. It reaches the runtime as the work unit's `turnLimit` and fails that one run.
- **`maxParallelMembers`** refuses an `invoke` with a retryable 409. It counts only members with work pending or running.
- **Enforcement.** The pi, claude, claude-cli and ollama runtimes enforce `turnLimit`. The copilot runtime cannot and logs that it did not.

Past `maxAgents`, `maxTurns` or `deadline` the manager calls `escalate` on the root, once, with a
manager-written digest. It closes nothing. The root stays open, waiting on a person, and its members
stay alive and idle.

- **A root input opens a fresh budget window.** That is a person's message, the initial signal or a
  recurrence. `turns` restart from zero, and `deadline` moves to the input plus its window.
- **A member's result is not a root input.**
- **After an escalation the deadline no longer applies.** An expired budget never holds back dispatch.
- **A member that is itself a Coordinator's root** still closes with its result when it escalates.

**Turns count on the conversation whose own status they are.** A member's run
finishing increments the member's own `turns`, not its parent's. Several
members finishing at once is one turn on the parent, when the parent's own run
that read their results completes.

### The invoke cycle guard

**A Coordinator invoking itself, directly or through others, never
terminates**, so it is refused rather than merely bounded by depth.

On `invoke`, the manager collects the calling conversation's own
`coordinatorRef`, then walks its `causedBy` chain to the uncaused root
collecting each ancestor's. An invoke whose target resolves to a Coordinator
already in that list is refused, naming the repeated Coordinator.

**No depth limit exists elsewhere.** A tree may nest as deep as every level's
own budget allows. Only a repeated Coordinator is refused, never a long but
acyclic chain.

A separate, STATIC check catches a cycle built directly into `agents[]`. A
Coordinator's own `Ready` walks its `coordinatorRef` entries and reports
`False`, naming a Coordinator that reappears on the path, rather than
recursing into it again.

The live `invoke`-time guard above catches what that check cannot —
`agents[]` edited into a cycle after a chain through it already exists.

### `status.brief`: what a conversation is about

**One or two sentences, written by the agent, replacing what came before.**
Reported as `brief` in `/work/done` beside `result`, recorded LATEST-WINS —
the same rule as `runtimeContextId`.

- **Never a summary of what happened.** It states what the conversation
  CONCERNS — the objects, the ask — not where it stands. Status already
  carries that.
- **A report that omits it leaves the stored brief unchanged.** A runtime that
  never sends one leaves `title` as the only description.
- **The manager parses nothing to get it, and reads it for no decision of its
  own.** It exists for a reader picking a conversation without reading its
  transcript — a Coordinator's `list_conversations`, the channel-reader
  projection, the console's conversation list.

### Deployment posture: `global.agentops.wiringMode`

**A chart-rendering choice, not a CRD field.** It decides how each ENABLED
bundle renders its routes, release-wide:

| Value | Each enabled bundle renders |
|---|---|
| `pipelines` (default) | an inline `Pipeline` per route, same as every release before this one |
| `coordinator` | a standalone `AgentCapability` per route, gathered into one chart-rendered `Coordinator` |

- **`global.demo.enabled: true` selects `coordinator` when the value is left
  unset.** An explicit value wins either way — `wiringMode: pipelines` under
  demo mode keeps today's single-Pipeline demo.
- **A two-privilege bundle (home-assistant) still ships two `AgentCapability`
  objects under `coordinator` mode**, never merged — the same privilege split
  `pipelines` mode keeps.
- **The chart-rendered Coordinator claims every enabled bundle's source** —
  the same ones its `pipelines`-mode routes claim — plus the self-heal
  reaper's own scheduled `signals/cron` claim, below, when the reaper is on.
- **No API-server exclusivity exists between the two kinds.** An operator may
  hand-write a `Pipeline` and a `Coordinator` claiming the same source in the
  same cluster, whatever the chart last rendered. The API server accepts
  both and fans the source out to each.
- **Demo mode exercises that many-to-many sharing by default.** Under a
  resolved `coordinator` mode, the kubernetes bundle renders one additional,
  plain `Pipeline` (`global.demo.wiringShowcase`, nullable like
  `wiringEnabled`) alongside the chart-rendered `Coordinator` — the SAME
  observing route, reused rather than duplicated, claiming the same cluster
  Events source and the console's chat source the Coordinator already
  claims. A cluster `Warning` event then opens two conversations side by
  side, demonstrating both wiring primitives at once instead of only the
  orchestrator.

### The self-heal reaper

**An ordinary `agents[]` entry, shipped by `coordinator` mode alone — no new
CRD.** It surveys its own Coordinator's open roots on a configured schedule
(`reaper.schedule`, four times a day by default) and closes the ones it
judges healed.

**OFF by default** (`reaper.enabled: false`). A survey conversation is real
LLM cost whether or not anything is stuck, so an install turns it on rather
than carrying it the moment `coordinator` mode is.

| Step | Does |
|---|---|
| a `signals/cron` signal on its configured schedule, claimed on the chart-rendered Coordinator | opens a conversation running the Coordinator's own coordinating agent |
| the coordinating agent | recognises the cron signal and `invoke`s the reaper's `agents[]` entry |
| the reaper | calls `list_open_roots`, then `invoke`s the SAME capability named in each root's `members` to re-check it |
| a re-check reporting the condition cleared | the reaper `close`s that root, naming the re-check as the reason |
| a re-check still finding the condition present | the root is left open for the next scheduled run or an escalation |

- **It holds no domain toolset and no domain `MCPConfig`** — only the
  coordination reach through `agentops-coordinate` and the aops `MCPConfig`.
  It reaches a domain agent only by invoking it, never by calling that
  agent's own tools.
- **A root with more than one `members` entry heals only once EVERY entry's
  re-check reports clear.**
- **It never closes the root that invoked it.** `list_open_roots` excludes
  that root at the listing step, below, and `close` refuses it even named
  directly.
- **Domain agent prompts carry a matching self-close instruction.** An agent
  may `/close` its own conversation once it judges the problem resolved,
  reusing the ordinary `/close` path, which carries no reason. It is a no-op
  where no thread is bound — the shape every `coordinator`-mode member
  conversation has. The delta spec is `coordinator-self-heal`.

### Coordinator-owner reach: `list_open_roots` and the widened `close`

**A caller acting for a Coordinator may see and close that Coordinator's own
open roots — never a member, and never another Coordinator's tree.** This is
how the reaper, an ordinary member rather than a root, reaches roots it did
not cause.

- **The manager resolves which Coordinator a caller acts for** by reading its
  own `coordinatorRef` first and, if empty, walking `causedBy` to the
  UNCAUSED root and reading that root's `coordinatorRef` instead — the SAME
  walk the invoke cycle guard above already performs.
- **`list_open_roots()` returns every open, uncaused root naming that
  Coordinator**, excluding the caller's own root: name, title, brief, phase,
  plus `members` (the root's direct `agents[]` entry names). Never a
  transcript or a run.
- **`close` widens for a caller that resolves to a Coordinator.** It may
  also close any open, uncaused root of that SAME Coordinator, other than
  its own ancestor root. A member is still never a valid target, and
  neither is a different Coordinator's root.
- **A caller resolving to no Coordinator** — an ordinary Pipeline-addressed
  conversation — is refused outright for both.

See [the aops MCP server contract](contracts.md#the-aops-mcp-server-contract)
for the full verb and bound table.

## Capacity: how many run at once

**A conversation is active while a runtime pod exists for it.** That is the
only thing either cap below counts.

**Two independent pools, never one shared number:**

| Pool | Env | Default | Counts |
|---|---|---|---|
| conversations | `MAX_ACTIVE_CONVERSATIONS` | **5** | an uncaused conversation, no `spec.causedBy` |
| members | `MAX_ACTIVE_MEMBERS` | **5** | a Coordinator member — a conversation an `invoke` created, `spec.causedBy` set |

- **Each is measured from the live pod list, never from conversation
  status.** A pod stuck unschedulable, or a status patch lost to a conflict,
  cannot invent capacity in either pool.
- **A full pool never blocks the other.** Admission, FIFO ordering, idle
  eviction and the freed-slot pickup below each run per pool, so five busy
  Coordinator roots cannot leave every member `Pending` behind them, and a
  full members pool cannot stall an ordinary conversation either.
- **Total simultaneous pods can reach the sum of both** — 10 by default,
  where it was 5 before the members pool existed.
- **A pod whose conversation record cannot be read counts toward
  conversations.** That is the conservative reading. It never invents
  capacity for a member.
- **A conversation that finished and let its pod exit is `Idle`.** It costs
  nothing and does not count in either pool, which is what makes a small
  default safe.
- **`maxRuntimes` / `MAX_RUNTIMES` is the deprecated spelling of
  `maxActiveConversations`**, honored for one release when the new key is
  unset, and it feeds the conversations pool only. The manager logs it at
  startup.

**Over-cap work queues, it is not dropped.** A conversation that cannot be
admitted gets phase `Pending`: no runtime pod, no chat topic, no MCP ConfigMap,
no dispatch.

- **Suppressing the topic is the point.** It is what stops a thousand signals
  becoming a thousand chat threads before anyone has read the first one.
- **Its inputs, `correlationId` and pipeline wiring snapshot are kept**, so
  equality routing treats it exactly like an admitted conversation — a
  matching signal recurs onto it rather than opening a second one.
- **The Conversation CR *is* the queue**, so the backlog survives a manager
  restart with no extra CRD.

**Admission is FIFO by creation time, within a conversation's own pool.** A
pending conversation takes a slot only when one is free in its pool, and
only when no older waiter of that SAME pool needs it first.

No priority, no fairness classes between pipelines, and no borrowing across
pools.

A freed slot is filled at once, from the same pool the freed pod belonged to
— the reconciler watches runtime pod deletions — with a periodic requeue as
the backstop. On admission the conversation proceeds normally: topic, MCP,
pod, dispatch.

**A pending conversation has no thread**, so one notice goes to the originating
channel's general surface when it enters `Pending`, and only then.

Two bounds keep this honest:

- **`maxQueuedConversations`** (`MAX_QUEUED_CONVERSATIONS`, default **50**) caps
  the backlog itself. Beyond it `/signal/inbound` declines to create a
  conversation and reports the batch dropped for capacity — chat senders are
  told on the surface they typed on, alert and job origins are logged. Window
  reuse is unaffected: the bound gates new objects, not new inputs.
- **`global.agentops.runtimeDefaults.idleTtlMinutes`** (`RUNTIME_IDLE_TTL_M`)
  defaults to **1**, so a finished conversation returns its slot within a minute
  instead of holding it for ten. A `runtimes:` entry overrides it per runtime.
  - The trade is latency, not memory. The context lives on the context volume and
    resumes with its context.
  - An idle pod may also be evicted early to admit waiting work. That deletes
    the pod only, and the conversation resumes on its next input.

### Releasing a runtime by hand — `/exit`

**Eviction covers one half of this.** Something is waiting, so the longest-idle
pod is taken.

**The half it cannot cover is when nothing is waiting yet.** Nobody is blocked,
so nothing evicts, and the pod holds its slot, its checkout and whatever its
runtime keeps resident until the idle TTL expires.

Installs that *raise* that TTL — to avoid re-cloning a large repository or
re-warming a local model on every message — are exactly the ones where that wait
is longest.

**`/exit`, sent in a conversation's own thread, deletes that conversation's
runtime pod and nothing else.** The conversation, its threads, its inputs, its
run history and its context handle all survive.

The next message admits it again with a fresh pod — the same outcome an eviction
already produces, reachable by a person.

**It is the same release in both directions.** `/exit` and eviction share one
definition of idle — `dispatch.NeedsWorker`: nothing inflight and nothing
on the input queue — so a conversation releasable by one is releasable by the other.

It refuses rather than forces:

| Situation | What happens |
|---|---|
| Nothing inflight, nothing queued | Pod deleted. The reply says whether the context survives |
| A run in flight | **Refused**, naming the run and offering `/close` |
| Input queued | **Refused** — the pod would be recreated immediately |
| No pod running | Reported as nothing to release, not an error |

**The mid-run refusal is not politeness.** Deleting a pod mid-run:

1. Creates the replacement at once — the inflight run still needs a worker.
2. Hands it nothing from `/work`.
3. Idles it out the *long* TTL until it is reaped.
4. Clears the inflight state, fails the claim so the input is delivered again,
   and **re-runs work that may already have acted**.

Abandoning a run is `/close`'s job, and `/close` does it safely by ending the
conversation so nothing re-dispatches.

**The reply states what the release cost.** Where the runtime can carry context
across a pod loss — `contextStorage` against the configured context volume — it
says the conversation keeps its memory.

Where it cannot, it warns that the next message starts fresh. That is the same
loss the idle TTL would have caused, said at the moment somebody chooses it
rather than discovered later.

**`/exit` and `/close` are one word apart and not interchangeable.**

| Command | Releases | Keeps |
|---|---|---|
| `/exit` | the runtime pod | the conversation and its thread |
| `/close` | the conversation | nothing running. The thread is archived |

`/pipelines` lists both with that difference.

**Consequence worth knowing:** a Pipeline named after a manager command
(`pipelines`, `agents`, `help`, `start`, `exit`, `close`) cannot be reached by
that command. The interception happens before the Pipeline lookup, which is
what makes the commands reliable.

## How a message travels

**A surface is anywhere a person reads or writes** — a chat, a console, a ticket
queue, anything an adapter serves.

**One surface is usually two objects**: a **signal source** (where a message
enters) and a **channel** (where messages are read). Neither implies the other,
and either can exist alone.

Everything below is transport-agnostic. Nothing in the model knows what a
surface is made of. The flow is one diagram, kept as its own source:
[`diagrams/message-flow.mmd`](diagrams/message-flow.mmd).

**Two kinds of message, one path.** What a person sends and what the agent
answers are both messages on one conversation.

They enter at different ends — a person's through a source, the agent's from its
runtime. From the conversation onward they are delivered by the same rule.

**The rule is decided per destination, never per message.** A message is
delivered to every bound channel except the one it entered on, because that
surface displayed it already.

**"Already seen" is a fact about a surface, not about a message.** A person's
words are new to every channel but the one they typed on.

That single rule covers the cases that otherwise need special handling:

| Message enters on | Read on | Delivered |
|---|---|---|
| surface A | surface A | no — A displayed it when it was typed |
| surface A | surface B | yes, attributed to its sender |
| the agent | any bound channel | yes |
| a source with no matching channel | every bound channel | yes — nobody has seen it |

**One function enqueues every message.** An input, a run reply, an escalation and a notice all pass through `chat.FanOutThread`, which enqueues each to the `out.<channel>` queue of every bound channel in the order it happened.

Each Channel has its own queue, so a channel that is slow or down never delays another.

**An adapter takes a queued message in three steps.** It reads without taking the message, acknowledges to hand it over, then reports done or failed within the kind's delivery TTL.

The manager never resends an acknowledged message, and a failure is final. The console is the one adapter configured to acknowledge on receipt, with no TTL and no report. See [the channel adapter specification](contracts/channel-adapter.md#acknowledging-an-operation).

**Whether the surface a message entered on displayed it is a fact about the
TRANSPORT**, declared by its adapter (`ChannelAdapter.spec.echoesOwnMessages`).

A chat app shows you your own message. A viewer that renders only what it is
sent does not, so it receives its own users' messages like any other
destination.

**The order is the record.** A conversation holds its messages in sequence, so a
surface that joins late, a viewer that reloads, and a conversation that is
reopened all read the same history in the same order.

**The record lives on the run that consumed the message**
(`status.runs[].inputs[]`): its text, when it arrived, the surface it entered
on, and who sent it.

The waiting inputs are not on the record. They ride the `in.conversation`
convoy queue until the run settles them, and the run's `inputs[]` is then the
only copy of what a person said.

For one release the deprecated `spec.inputs[]` still exists on the record. The
migration sweep reads both places and moves a legacy input to the queue,
then the next release prunes the field.

Text is inlined up to a cap and marked as a fragment beyond it, so a large
payload is not copied into the conversation object.

## Restart resilience

**Every piece of live state has one declared home**, chosen by what the state is:

- **The Kubernetes API** — configuration lives here, recovered by reading.
- **The state store** — the one seam the manager reaches conversation state,
  every accepted `Signal` and each source's cooldown window through.
  - The chart selects a backend with `stateStore.backend` (see
    [configuration](configuration.md#state-store)).
  - **Two backends ship.** `nats` is the default: a clustered JetStream KV
    and Object Store the chart runs as its own bundle, three servers by
    default. `kube` keeps the `Conversation`, `ConversationInput` and
    `Signal` custom resources, and the window in
    `SignalSource.status.cooldown[]` — select it with `stateStore.backend:
    kube`.
  - Under `kube` the store and the Kubernetes API are the same API. Under
    `nats` the store is the bundle's own servers, reached only by the
    manager.
  - Each source's `receivedTotal` and `lastReceived` counters live there too.
  - **Adapter cursors live there too** — the one string a channel or signal
    adapter persists per surface and key, read and written through
    `GET`/`PUT /channel/state/{channel}/{key}` and `/signal/state/{source}/{key}`. Under `kube`
    it is still the same `agentops.dev/adapter-state-<key>` annotation on
    the `Channel` or `SignalSource` an adapter upgraded across this change
    already wrote. Under `nats` it is a key in the `adapterstate` bucket.
  - Conversation state is the session id, threads, runs, phase and
    the message record. The record holds what people sent and what the agent
    answered.
  - **Waiting inputs are not on the record.** They ride the durable
    `in.conversation` queue, which no restart empties. The deprecated
    `spec.inputs[]` stays for one release while the migration sweep dual-reads it.
  - It survives any restart and any rescheduling.
  - **A thread binding's `undeliveredReply` rides the same home**, naming a
    run whose reply failed delivery, cleared once delivery succeeds.
  - **`claim` (holder, claimedAt) is retired.** It used to record which
    manager replica was dispatching a channel's `ensure-topic` op. The
    command processor's own dedup makes that unnecessary — a value a pre-upgrade
    record still carries is ignored, never trusted.
  - **Coordination state rides the same home.** `causedBy`, `coordinatorRef`,
    `status.budget` (per-level counts against the snapshotted limits),
    `escalatedAt`, `closeReason` and `brief` are all ordinary Conversation
    spec and status fields. A restart between a member's run being recorded
    and its result landing on the parent is closed by the reconciler
    re-deriving the missing append, exactly as a missing delivery is.
- **The command processor's queue logs** — accepted work, independent of the state
  store. The chart selects a backend with `commandBus.backend` (see
  [configuration](configuration.md#the-command-processors-nats)). The chart section keeps its
  `commandBus` name. `nats`, the default, shares
  the state store's server or runs a clustered one of its own. `memory`, one
  process's heap, is for tests only.
  - **A message moves by JetStream's own mechanics, and a task is a record.**
    The message is stored once, in one stream. Order per key, delivery, the
    acknowledgement and redelivery after an unanswered lease are the broker's.
    Each task's state is one record in a key-value bucket, written by the
    submitter and then by whoever holds the task. A succeeded task is kept only
    for its dedup window, and one never consumed for 7 days.
  - **Delivery is configured per message type.** A *regular* queue is read by
    competing consumers. A *sequential convoy* gives each key a temporary convoy
    queue with one consumer and one message in flight, so a key's messages run in
    order and different keys in parallel. A *hand-over* queue is read by an
    adapter over HTTP and served from the task records. A new type is one routing
    entry and needs no change to the bus.
  - **Declared bounded and lossy telemetry**, same as the activity ring
    below. The Conversation record stays the only durable truth — a lost
    log never loses a conversation, and the reconciler re-derives
    owed work exactly as after any restart.
  - A `202` or `200` from `close`, `exit`, `reopen`, `delete`,
    `reset-context` or `escalate` means the task was accepted onto this
    log, not that it ran. Read it back at
    [`/state/tasks/{id}`](contracts.md#accept-and-process).
- **A PersistentVolume** — state that genuinely *is* a filesystem: a
  conversation's accumulated context, and optionally its repository checkout.
- **Deliberately lossy** — bounded telemetry whose loss costs history, never
  correctness. It is documented as lossy and it reports its gaps.

**The manager mounts no volume.** Its state either derives from a Kubernetes
object, is a cache of a state-store record, or is telemetry.

A claim would pin it to one node and defeat rescheduling. It would also
create a second source of truth beside the backend it already has.

| Component | State it holds | Home | State store backend | A restart costs |
|---|---|---|---|---|
| Manager — reconcilers | none (reads CRs and the live pod list) | Kubernetes API | `kube`: the Kubernetes API's own guarantee | nothing |
| Manager — op queue | outbound channel ops | the command processor's `out.<channel>` queues, one per Channel | `commandBus.backend: nats`: quorum-committed. `memory`: one process's heap | nothing: an op nobody acknowledged is offered again on any replica, and an acknowledged one is failed when its delivery TTL passes, with no report. A failure is final, so `ensure-topic`/input cards/run replies/`close-topic` re-derive from conversation state missing their own marker once the cool-off passes ([below](#ending-a-conversation)) |
| Manager — accepted work (`close`, `exit`, `reopen`, `delete`, `reset-context`, `escalate`, inbound chat, `/coordinate/close`, `/coordinate/escalate`) | one task per accepted request, on the `conv` queue | the command processor's queue log | `commandBus.backend: nats`: quorum-committed. `memory`: one process's heap | nothing authoritative: the log is declared bounded and lossy, and the reconciler re-derives owed work exactly as after any restart |
| Manager — signal ingest (`ingest-signal`) | one task per admitted signal, on the `in.signal` queue | the command processor's queue log | `commandBus.backend: nats`: quorum-committed. `memory`: one process's heap | nothing authoritative: a dead task is visible in `/state/dead-letters` with its last error, and the adapter's own at-least-once re-send is the only replay — the adapter was already told `202` |
| Manager — thread undelivered reply | `status.threads[].undeliveredReply` | the state store, on the `Conversation` record | `kube`: the Kubernetes API's own guarantee. `nats`: the same quorum-committed guarantee, on the `conversations` bucket's entry | nothing: re-derived until delivery succeeds |
| Manager — ingest cooldown | `initiationId` suppression | the state store | `kube`: `SignalSource.status.cooldown[]`, the Kubernetes API's own guarantee. `nats`: the `cooldowns` bucket, quorum-committed | nothing inside the window |
| Manager — source receipt counters | `receivedTotal` and `lastReceived` per source | the state store | `kube`: `SignalSource.status`, the Kubernetes API's own guarantee. `nats`: the `receipts` bucket, quorum-committed | nothing: each count is serialized by the backend, so no increment is lost |
| Manager — signal publish and consume | every accepted signal, and its per-claimant routing state | the state store, surviving every restart and leader change | `kube`: `Signal` CRs, the Kubernetes API's own guarantee. `nats`: the `signals` bucket, quorum-committed | no acknowledged signal: the new leader resumes every non-terminal `Signal`, and routing is idempotent |
| Manager — admission | active/pending counts | live pod list + conversation phase | `kube`: the Kubernetes API's own guarantee. `nats`: the `conversations` bucket's own guarantee | nothing |
| Manager — activity ring | recent per-hop telemetry | **deliberately lossy** | none: not state-store state | recent history. Clients are told to resync rather than handed silence |
| Runtime pod | a conversation's accumulated context, repo checkout | PVC when enabled, else ephemeral | none: not state-store state | with `persistence.context.enabled` off, conversational context. With it on, nothing |
| Channel / signal adapters | transport cursors | the state store, through `/channel/state`/`/signal/state` | `kube`: the same `agentops.dev/adapter-state-<key>` annotation on `Channel` / `SignalSource`, the Kubernetes API's own guarantee. `nats`: a key in the `adapterstate` bucket, quorum-committed | nothing |
| Console backend | transcript buffer, config cache, activity index | Conversations and Signals read through the manager's [state read surface](contracts.md#the-state-read-surface), everything else rebuilt by Kubernetes list→watch and cursor replay. The transcript is a CACHE of `status.runs[]` | none: the console holds no state of its own, and holds no Kubernetes RBAC on either kind it now reaches through the manager. The frontend holds nothing at all | nothing authoritative. Acks and notices only |
| Housekeeping job | none (scans disk, lists conversations through the manager's state read surface) | the claims it mounts | none: not state-store state, and no Kubernetes grant on `Conversation` at all | nothing: it runs to completion on a schedule and every decision is re-made from scratch |

**The backend column names what a row's guarantee rests on.** Conversation
state, `Signal`s and the cooldown window go through the store.

A source's `receivedTotal` and `lastReceived` counters go through it too,
and under `kube` stay the same two status fields on the source. So does an
adapter's own cursor, the same annotation it always was.

- **Under `kube`**, a restart costs what the Kubernetes API's own guarantee
  allows. A write is acknowledged once the API server has it.
- **Under `nats`**, a restart costs what the clustered KV's own guarantee
  allows. Under the default three servers a write is acknowledged once two
  have it, so losing one server loses nothing. Only demo mode runs one server, and
  with one there is no second copy.
- **Reads of one record go to the server**, never a cache, so a
  compare-and-swap precondition is never a guess. Listings are served from an
  in-memory mirror kept current by a watch, since a full list of a large
  install is slow on either backend.
- **A future backend adds its own row**, stating its own guarantee.
- **Release is explicit.** The manager deletes a closed or evicted
  conversation's pod and ConfigMap itself under every backend, so no row
  depends on owner-reference garbage collection.

### What reclaims what, and why the manager cannot

**The two-stage lifecycle reclaims the Kubernetes API half.** Autoclose ends a
conversation, autodelete removes the object, and owner references take its
`ConversationInput` objects and MCP ConfigMap with it.

Both live in the manager, which already holds `delete` on conversations and
needs no disk to do any of it.

**The disk half cannot live there**, for two reasons:

- **The manager mounts no PersistentVolume by invariant.** A claim would pin it
  to a node, defeat rescheduling and become a second source of truth beside the
  CRs.
- **Reclaiming a workspace directory requires mounting the claim ROOT**, which
  is exactly the reach `subPath` isolation denies runtime pods.

So an opt-in `housekeeping` CronJob does it, under its own ServiceAccount with
**read-only** access to conversations and no agent code in its image.

It reclaims two things:

- **Orphan workspace directories** — `<claim>/<name>` where no `Conversation` of
  that name exists.
- **Orphan session transcripts** — files whose session id appears in no
  conversation and which are older than a grace period.

**The orderings differ, and each is a correctness argument rather than a
precaution.**

| Target | Order | Why |
|---|---|---|
| Workspaces | scan the disk **first**, list conversations **second** | A directory is created by the kubelet mounting a `subPath` for a runtime pod, and that pod exists only for a conversation that already exists. The CR always predates its directory, so anything visible in the scan had a CR before it, and a later listing sees it unless it was genuinely deleted. Reversing the order would let a conversation created in between look like an orphan |
| Transcripts | list **first**, plus a grace period | A conversation's context handle is written by `POST /work/done`, **after** the file exists, so a transcript for a run in flight is unreferenced and perfectly alive. The grace period must exceed the longest plausible run |

**A closed conversation is protected for free**, and this is the property the
split rests on: it still has a CR, so the same rule that identifies an orphan
retains its workspace and its transcripts.

**The job's listing is therefore phase-blind on purpose.** An "optimisation"
that skipped closed conversations to look only at live ones would reclaim the
state of every conversation an operator was deliberately keeping.

**The two halves never coordinate.** Autodelete removes the object, the
directory becomes an orphan, and the job reclaims it on its next run.

Enabling autodelete **without** the job reclaims the API half and leaves the
disk — correct with persistence off, a silent leak with it on.

**Adding state to a component means adding its row.** State that fits no row is
a defect: it is either a cache of a Kubernetes object, derivable from Kubernetes
objects, or declared lossy.

### What carries a conversation's context

**Three records exist for one conversation**, and conflating them is the first
way to get this wrong:

| Record | Where | Holds | Authoritative for |
|---|---|---|---|
| **Runtime context** | wherever the runtime keeps it — for the reference runtime, transcript files on the context volume | every message, tool call and model response | **the agent's memory** |
| Thread transcript | the chat surface, via bound channels | what a human said and was told | the human-visible history |
| Run history | `Conversation.status.runs[]` | the messages consumed + outcome + result, both truncated | what the operator knows |

**"Continue with full context" is a property of the first row only.** The others
are summaries, and neither can reconstruct it.

That is why a lost context is never simulated from run history: 2000-character
results with no tool outcomes would produce an agent that believes it remembers
and gives a plausible, wrong account of what it did.

**`status.runtimeContextId` is the runtime's opaque handle for that context.**
The manager stores it, hands it back on the next unit, and interprets nothing —
`session` is one backend's noun, not agent-ops'.

**It is latest-wins.** A run may legitimately end in a different context than it
was asked to continue.

Keeping the first handle would name something that no longer exists, so every
later message would repeat the same failed continuation and one recoverable loss
would become permanent.

**Continuity is promised only where it is possible.**
`AgentRuntime.spec.contextStorage` declares where a runtime keeps context —
`volume`, `external`, or `none`.

- **A runtime keeping it on a context volume the deployment does not provide can
  never continue anything.** Such conversations are single-run **by
  declaration**: they answer each message fresh and say so, rather than failing
  every follow-up for a configuration the operator chose.
- **A context that was promised and then lost is a different thing**, and fails
  the run.
- **The pod agrees with the promise.** Where there is no context volume, the pod
  built for such a conversation is the ephemeral one — it starts and answers
  fresh, which is what it was told it would do.
- **A backend that keeps no context on disk still mounts the volume it is
  given.** Continuity is impossible for it either way, and the mount is where
  the pod's filesystem lives rather than a promise about what outlives the pod.

#### Storage topologies for continuity

**Durable context does not require distributed storage:**

| topology | how | for |
|---|---|---|
| **Shared** | RWX claim, runtime pods anywhere | Longhorn, EBS-backed RWX, NFS |
| **Single-node** | RWO claim — or a node-affine `local` PersistentVolume — plus `global.agentops.runtimeDefaults.nodeSelector` pinning runtime pods to that node | clusters with no distributed provisioner |

**A `local` PV is the answer when there is no dynamic provisioner at all**, and
the chart binds one for you — see [Storage the chart did not
create](#storage-the-chart-did-not-create) below.

**Note the trap.** An RWO claim with runtime pods *unpinned* works until a
second conversation schedules elsewhere, then fails to attach, far from the
setting that caused it.

**The runtime pod is deliberately not given a host filesystem path for this.**
It executes agent code, and reaching the node's filesystem should not follow
from wanting durable context.

#### Storage the chart did not create

Either volume — context or workspace — can run against storage provisioned
outside the release, by values alone. **Three forms, all three on BOTH volumes:**

| Form | You supply | The chart |
|---|---|---|
| existing claim | `existingClaim` | renders no claim, references yours |
| volume by name | `volumeName` | renders a claim bound to it |
| volume by label | `selector` | renders a claim carrying that selector |

**Binding to a pre-created `PersistentVolume` needs the storage class turned
off**, and that is what `-` says:

| `storageClassName` | Renders |
|---|---|
| undefined or empty | no field — the cluster's default provisioner |
| `-` | `storageClassName: ""` — no class, bind to a pre-created volume |
| a name | that class |

**An absent field is not the same as an empty one.** The admission plugin fills
an absent `storageClassName` in from the cluster's default StorageClass, which
provisions a second volume and leaves yours untouched. Only an explicit empty
string declines that.

```yaml
persistence:
  context:
    volumeName: agentops-context-pv
    storageClassName: "-"
```

**The chart renders no `PersistentVolume`.** A pre-created volume is by
definition not the release's to create, and a release that created one would own
the lifecycle of storage holding agent context it did not put there.

**The resolved claim name follows to every consumer** — the `AgentRuntime`, the
manager's bootstrap default, the reclaiming job and the mount probe. There is
nothing to restate.

#### Keeping the live context off the durable volume

A shared RWX volume has a failure mode worth naming.

On 2026-08-20 a node reboot corrupted the filesystem on one. The live context
**was** that volume. So a single damaged filesystem took every conversation's
context with it, and stopped every runtime pod from starting.

The whole install was down for fifteen hours.

`AgentRuntime.spec.contextSync` changes what the volume holds. The live context
moves to pod-local storage, and the volume keeps a **snapshot** instead:

```yaml
spec:
  contextStorage: volume
  contextSync:
    paths: [".claude/projects/-workspace/**"]         # include globs, relative to HOME
    exclude: ["**/*.lock"]                            # churn inside those paths
    interval: 2m                                      # "0s" = work boundaries only
    retain: 3                                         # previous copies kept
```

**Three things follow, and each addresses one half of that outage:**

- **A run already going survives the volume going bad underneath it.** Its
  context is local. The volume is only a copy.
- **The agent container loses its mount of the volume entirely.** Only the sync
  process holds it, so an agent can neither read another conversation's context
  nor write to the volume at all.
- **A checkpoint that finds nothing changed writes nothing.** When something did
  change, only the changed files are copied, and unchanged ones become hardlinks
  into the previous copy. A conditional-but-full copy every two minutes would
  *increase* writes to the fragile filesystem — the opposite of the goal.

**The runtime declares it, not the chart** — the same rule `contextStorage`
follows, for the same reason. Only the runtime knows where its backend keeps
context, and a wrong guess persists nothing while looking configured.

**Which is why the VENDOR'S BUNDLE ships the declaration for the runtime it
ships.** The value above is `runtime-claude`'s, and it is the default in
`chart/charts/claude/values.yaml` — beside that runtime's image and its model
credential, which live there for the same reason.

`chart/charts/ollama/` ships its own, `.agentops/contexts/**`,
`chart/charts/copilot/` ships `.copilot/session-state/**`, and
`chart/charts/pi/` ships `.pi/agent/sessions/**`, for the same reason again.
So a default install with a context volume runs synchronised without
anyone setting anything.

**Not the release-wide runtime defaults.** Those are what every runtime
inherits, and an include list is one vendor's filesystem layout: it
describes where claude-code files transcripts and means nothing to
another backend.

**Running one means replacing the paths** with its own, in the same
section that carries its image and credential — a runtime that declares
none gets no synchronisation, and nothing is inferred on its behalf.

**`paths` is an *include* list.** Caches and tool state are then excluded by
construction, rather than by a list that has to chase every file a vendor adds.

**Absent means the unsynchronised pod** — the context volume mounted directly,
no sidecar. That is what a third-party runtime declaring nothing gets, and what
clearing `paths` restores.

**So does an install with no durable context volume**, whatever the runtime
declares. There is nothing to snapshot to, so the pod is the unsynchronised one
with *ephemeral* context, and the conversation is told its context is not
promised rather than failing to start.

That is the same answer continuity resolution already gives — see
`contextStorage` above. **The two agree by construction:** a pod that
failed here instead would make the manager promise a fresh answer and
then produce nothing.

A missing sidecar image falls back by the same one rule.

**Synchronisation strands existing context.** Without the sidecar, context sits
at the claim root. With it, each conversation reads its own subdirectory, which
starts empty.

Any conversation that already holds a context handle will fail its next run
rather than answer without memory — the continuity rule working, not a
defect. Clear each one with the reset verb below.

**On an install upgrading onto the default, that is every conversation
holding a handle.** `CHANGELOG.md` carries the version it lands in.

**Copies are labelled.**

| Taken | Label | Means |
|---|---|---|
| at a work boundary | **quiesced** | consistent |
| mid-run | **best-effort** | may hold a partially written file |

**Mid-run copies are still taken**, because a long run is exactly what a crash
would otherwise lose in full. `retain` keeps the older copies, so a torn one
costs a fallback rather than the context.

**What it does not fix:** a `SIGKILL` still loses whatever was written since the
last checkpoint. `interval` bounds that window. Nothing removes it.

#### When context is gone for good

A conversation whose context store was destroyed used to have two options, both
bad:

- **Fail every run forever**, because a promised context that cannot be reached
  fails rather than silently starting fresh.
- **Be deleted**, throwing away its threads and its whole history for an
  unrelated reason.

`POST /command/conversations/{name}/reset-context` is the third (the
[conversation commands contract](contracts.md#the-conversation-commands-contract)).
The route was `/channel/conversations/{name}/reset-context`, now retired. It
clears the handle, keeps the conversation, its threads, its inputs and its
recorded runs, and states the loss on every bound thread.

**It is explicit and operator-initiated, always.** A failed continuation never
triggers it.

An automatic version would be indistinguishable from the silent degradation the
continuity rules exist to forbid: an agent quietly answering without its memory,
and nobody able to tell.

### The reply is a fact, not a queue entry

**`POST /work/done` records the run result and enqueues the reply** — the fast
path, unchanged.

**It is no longer the *only* path.** Reconciliation enqueues a `send` for any
completed run whose result is recorded and whose bound thread carries no
delivery marker.

The reply's op id is stable per conversation × channel × run, so the two dedup
against each other.

A manager restart between the result landing in `status.runs[].result` and an
adapter delivering the op therefore re-derives the answer instead of dropping it.

**Marking happens when the op is reported done**, which is what makes the two
directions safe:

- An op lost before completion is re-derived.
- One completed before the restart is not.
- A fan-out interrupted after one of three threads succeeds completes the other
  two without repeating the first.

**Runs recorded by a manager older than this mechanism carry no
`deliveryTracked`.** They are backfilled as delivered without sending anything.
Otherwise upgrading would re-post every recent answer to every bound thread.

### Read state, per thread

A conversation records how far each bound channel has **read** it, on the
binding rather than on the conversation:

```yaml
status:
  lastActivity: "2026-08-13T11:04:00Z"
  threads:
    - channel: telegram
      threadId: "4242"
      readTracked: true
      readAt: "2026-08-13T11:04:00Z"   # read there
    - channel: console
      threadId: console-uid-abc
      readTracked: true                # bound, never read -> unread here
```

Where the transport can tell one reader from another, each binding also carries
`readers[]` — a bounded list of `{key, readAt}`:

```yaml
    - channel: console
      threadId: console-uid-abc
      readTracked: true
      readAt: "2026-08-15T09:00:00Z"    # channel-wide: has anyone seen it
      readers:                          # per identity, bounded at 50
        - key: "sha256:9f2a…"           # opaque; the adapter hashes, salted
          readAt: "2026-08-15T11:04:00Z"
```

**`readAt` stays the CHANNEL-WIDE mark, and the list is an OVERLAY on it.** A
Telegram topic is read or it is not, and there is nobody to attribute that to.

An adapter that reports no reader keeps reporting only the channel-wide mark and
stays fully conformant.

**The key is opaque to the manager.** The reporting adapter computes it — the
console as a salted hash of whoever is signed in — and the manager stores it
exactly as it stores `threadId` and `runtimeContextId`: verbatim,
uninterpreted, never derived here.

So a conversation records THAT someone read it and when, and never WHO. No
address reaches etcd, a backup, or the console's YAML tab. `POST
/command/conversations/read` refuses a key containing `@`, since it cannot
otherwise tell a hash from a
plaintext address.

**A reader with no entry inherits the channel-wide mark** — a teammate who
joined today, and equally one the LRU evicted at 50.

That is the `readTracked` backfill argument one level down: the alternative
hands somebody who just arrived a namespace-sized backlog they can act on none
of.

**Who started it has seen it.** `spec.originReader{channel,key}` records the
opaque key of whoever originated a chat conversation. The manager stamps that
reader's watermark the moment it creates their thread — the same moment it sets
`readTracked`.

Read exactly once, and per channel, since keys live in the originating surface's
own key space. Without it a conversation you had just
typed came back to you as unread before any answer could exist.

**The grain is the thread, therefore the channel.** A conversation bound to
Telegram and the console has two audiences reading it in two places, and one
shared mark would let a Telegram reader clear the console's.

Reading it on one channel says nothing about any other.

**A thread is unread, for a given reader, when either holds:**

- `status.lastActivity` is after that reader's watermark.
- The binding carries `readTracked` and there is no watermark at all.

"That reader's watermark" is their `readers[]` entry, and the channel-wide
`readAt` when they have none.

**A channel with no binding on a conversation is never unread there.** With no
thread there is no watermark and no claim to make.

**The watermark is written only by the manager**, on a report to [`POST
/command/conversations/read`](contracts.md#the-conversation-commands-contract)
(the route was `/channel/read`, now retired). No reporter and no console
writes it to the Kubernetes API.

Two rules make it safe to report from a browser:

- **Monotonic.** A report at or before the stored value is skipped: not written,
  not an error. Without it two browsers racing — one showing a stale page —
  would un-read a thread the other just cleared.
- **Clamped to the manager's clock.** A report ahead of `now` is written as
  `now`. Without it one client with a skewed clock marks all future activity
  read forever, and nothing arriving later is ever new again. It is the same
  clock that stamps `lastActivity`, which is what the watermark is compared
  against.

**Reporting is optional per adapter.** One that never reports leaves its threads
unread, which is inert for every surface that does not render unreadness — today
that is everything but [the console](console.md#unread).

**A binding without `readTracked` predates the mechanism and is treated as
read.** It cannot be told apart from one nobody has read, and no timestamp can
separate them — the same shape as `status.runs[].deliveryTracked`, taking the
same fix for the same reason.

Without it the first upgrade presents every conversation in the namespace as
new. The manager sets `readTracked` on every binding it creates from that point
on, for every channel, so the rule stays one rule.

**The console counts unread MESSAGES, not just lateness.** Its own rule —
which kinds count, and the per-conversation `unreadCount` it derives from
them — is [the console's own](console.md#unread), built on this watermark
rather than replacing it.

A reader may also RECLAIM a message as unread. `POST
/command/conversations/read` accepts `rewind` beside `readAt`, moving that
reader's own watermark backward instead of forward, still named and still
clamped — see [the conversation commands
contract](contracts.md#the-conversation-commands-contract).

### Telemetry says where it lost the thread

**The activity ring stays bounded, in-memory and lossy.**

**What it does not do is present a gap as quiet.** A cursor it cannot serve —
evicted, or issued by a previous manager process, since the sequence restarts at
1 — is answered with a resync.

The console renders that as an explicit gap in its timeline.

Conversations, topology and configuration are unaffected: those are read from
Kubernetes.

## Ending a conversation

**`/close` in a conversation's thread ends it.** The manager intercepts the
command on the reply path, before it could become an input for the agent,
posts a farewell to **every** bound thread, and closes the `Conversation`.

**The HTTP call accepts. The manager performs it afterward**, on the command
bus (see [Restart resilience](#restart-resilience) and
[Accept and process](contracts.md#accept-and-process)). The model below is
what eventually happens, not what happens inside the request.

- **Any sender who can post in the thread may use it.** No surface in this
  system authorizes individual senders, and inventing that here would be the
  only such check.
- **`/close` is honored mid-run.** The runtime pod goes and the farewell says
  the in-progress work was abandoned, because an agent that has gone off the
  rails is exactly when the command is wanted.
- **On a channel's general surface** there is no conversation to end, so it
  answers with usage and creates nothing.

**Closing is not deletion.** A closed conversation reaches phase `Closed` and
stays there: inert, but intact.

The transition:

1. Tears down the runtime pod and the `agentops-mcp-conv-<name>` ConfigMap.
2. Archives every bound thread with one `close-topic` op.
3. Releases the capacity slot to whatever is waiting.

The object, its `status.runs[].result`, its `runtimeContextId` and its volume
state are all left alone. That is what makes it **reopenable**, and it is why
closing is cheap enough to use — the old `/close` destroyed the record, so
nobody reached for it.

**Exhaustively, `Closed` means:**

- No runtime pod, no MCP ConfigMap, no dispatch and no work units.
- No capacity consumed and no place in the pending backlog.
- Excluded from equality routing, so a signal carrying the same
  `initiationId` opens a NEW conversation (`-N` suffixed) rather than
  recurring onto the closed one.
- Absent from every pipeline.
- `status.closedAt` stamped, which is the origin of the delete clock.

**A reply typed into a closed thread is answered with "this conversation is
closed" and creates nothing.** An input there would never dispatch.

**Closing cascades through `causedBy`, for every originator.** A human
`/close`, the console's bulk close, and the idle timer all close every LIVE
descendant recursively, through the path the coordinator's own `close` verb
already used for its members. A plain conversation closes as before.

**Deletion is a second verb** with its own trigger, window and flag.

- **`kubectl delete conversation` still works**, and the
  `agentops.dev/close-topics` finalizer still covers it. It enqueues one
  `close-topic` op per bound thread that is not already archived and lets go
  once they complete, or after a bounded 2-minute grace so an adapter that is
  down can never wedge a deletion.
- **Deleting a conversation that was properly closed** finds its threads
  archived and releases immediately.

**`close-topic` used to be the one operation not derivable from CR state.** It
no longer is.

The reason it WAS is worth keeping: it was enqueued while the object was
disappearing, so there was nothing left to record against and a failure had to
be terminal or deletion would wedge.

Now that the object survives its close, `status.threadsArchived` records which
threads are done, an unarchived thread is simply an archive still owed, and
reconciliation re-derives it. Only the deleting path keeps the old protection,
from the finalizer's grace.

**Deletion tells the threads.** A closed conversation's threads were told it
could be reopened, and deleting it makes that false.

Every deletion — autodelete, the console's verb, or `kubectl delete` —
enqueues one `delete-conversation` operation per bound thread before the
finalizer releases, carrying a notice that the conversation and its record are
gone and that a new message starts a new one.

- **It replaces `close-topic` on that path**, so a conversation being deleted
  receives one operation, not two.
- **Like `close-topic` before it, the operation is not re-derivable** — the
  object is disappearing — and the finalizer's 2-minute grace releases
  regardless, because a deletion must never be wedged by an adapter that is
  down.

**Deleting cascades through `causedBy` too**, for every originator: every
conversation reachable from the deleted one is deleted first, recursively.
Nothing is skipped as not-yet-closed, since the close cascade above already
closed the whole subtree before any of it could be deleted.

### Reopening

A reopen:

1. Sets the phase back to `Idle`.
2. Clears `status.closedAt`, which stops the delete clock.
3. Leaves every materialized ref **exactly as it was**.

**Refs are snapshots whose content is re-read at every use.** A reopen that
re-resolved wiring would do the one thing the snapshot rule forbids: let a
Pipeline edit re-wire a conversation that already exists.

A reopened conversation is the same conversation with the same profile and the
same capabilities, or it is a new conversation wearing an old name.

**Continuity is restored where it was promised.**

| `AgentRuntime.spec.contextStorage` | On reopen |
|---|---|
| `volume` | the workspace directory and the context handle are both still there, so the agent resumes |
| `none` | it answers fresh and says so, exactly as a resume already does |

**A missing `AgentProfile` or `Channel` fails the reopen and names it**, rather
than producing a conversation that looks alive and can never dispatch.

**Threads are re-established through an ordinary `ensure-topic` carrying the
archived thread id as a hint.**

- An adapter whose transport can un-archive returns the same id and the
  conversation continues where it left off. Telegram does.
- One that cannot ignores the hint and returns a new id, which is already
  correct.

A reopened conversation may therefore continue in its old thread on one channel
and a fresh thread on another. That is what those two transports can actually
do, and both are recorded in `status.threads[]`.

### The two windows

**Both are off by default**, and they measure different things from different
origins:

| Setting | Closes/deletes | Measured from |
|---|---|---|
| `retention.autoclose.idleAge` | a **finished** conversation | **last activity** — the most recent run or input |
| `retention.autodelete.closedAge` | a **closed** conversation | `status.closedAt` |

**"Finished" means all of:**

- Phase `Idle`.
- Nothing waiting on the conversation's input queue.
- No inflight run.
- No runtime pod.
- Every recorded run delivered to every bound thread.

**That last clause is not decoration.** A conversation goes `Idle` the moment
its result is recorded, while the reply may still be an unclaimed `send` op, so
closing on `Idle` alone can archive a thread out from under its own answer.

**The autoclose window is idle time, never lifetime.** A conversation created
last week that answered an hour ago is busy, not old.

**There is deliberately no "close as soon as the answer is delivered" mode.**
The person who just received an answer is the most likely person to reply to it,
and a closed conversation sends their reply to a new conversation with none of
the context.

The idle window protects the follow-up question.

**The record argument belongs to the DELETE window.** `status.runs[].result` is
the only place an answer lives in the Kubernetes API — the console projects its
transcript from the CR, and metrics keep aggregates only.

So choose `closedAge` as "how long do I want to be able to read this", not "how
long until it is tidy". A conversation bound to no channel has no transport copy
anywhere.

**Both timers are self-scheduled requeues rather than sweeps.** The reconciler
is already invoked per conversation with the state the decision needs, so a
periodic list would re-read everything to act on almost nothing.

Each spreads its first pass with jitter, because enabling either on an
established install makes everything eligible at once.

**One gesture, not one implementation per surface.** A surface that ends several
conversations at once — the console's [bulk close](console.md#closing-a-batch) —
sends each of them the same `/close` on the thread it holds, so all of the above
happens per conversation, identically.

**A channel's own reach is exactly the threads it holds.** No adapter
contract operation and no CRD field lets a channel close a conversation it
does not hold a thread on.

An addressed reply is the only input a channel can post. That path answers
nothing but a typed `/close` or `/exit`, on a thread the channel already
has.

**The one remote close verb sits outside that reach entirely.** `POST
/command/conversations/{name}/close` (the [conversation commands
contract](contracts.md#the-conversation-commands-contract)) closes a
conversation by name.

It is reached by the dedicated command credential alone — never a
channel's own token, and never gated by which thread a channel holds. That
is why the credential is scoped and guarded separately from every adapter
token.
