## [19.0.0] — 2026-11-14

**BREAKING.** The default state backend is now `nats`, the manager accepts
work through a durable command bus, and channel adapters read, acknowledge,
then report each op. Read [Upgrade](#upgrade-1) before upgrading.

- `manager` 0.62.0, `console` 0.41.0, `channel-telegram` 0.27.0,
  `housekeeping` 0.3.0, `mcp-aops` 0.2.0, `runtime-claude` 0.13.0,
  `runtime-copilot` 0.2.2.
- `signal-alertmanager` 0.9.0, `signal-cron` 0.3.0, `signal-ha` 0.5.0,
  `signal-k8s-events` 0.6.0, `signal-pulse` 0.3.0, `signal-telegram` 0.7.0,
  each sending a `signalId`.
- Bundles `prometheus` 0.2.3, `pulse` 0.2.1, `home-assistant` 0.2.3,
  `kubernetes` 0.4.2 and `telegram` 0.6.0, each shipping the adapters it
  embeds, above.

### Added

- A new values key, `stateStore.backend`, selecting where the manager keeps
  conversation state. Exactly one backend may be selected, and the render
  refuses an unknown value. The key covers `Signal`s and each source's
  cooldown window and receipt counters as well as conversations.
- A new `nats` state backend, a clustered JetStream KV and Object Store the
  chart runs as its own three-server bundle. It passes the same conformance
  suite and bench as `kube`.
- **BREAKING: the default backend is now `nats`, not `kube`.** State lives on
  the bundle's own clustered volumes, not the Kubernetes API —
  `kubectl get conv` and `kubectl get sig` no longer show anything live on a
  fresh install. Pin the old behaviour with `stateStore.backend: kube`.
- **BREAKING: a default install now runs three more pods and three more
  volumes**, for the `nats` bundle.
- Retention behaves the same on both backends. Deleting a conversation now
  also releases the bodies of its queued inputs, deleting a source clears its
  receipt counters as well as its cooldown window, and under `nats` a
  conversation's runs are removed with it and a periodic sweep catches what a
  crash left behind. A conversation keeps its newest ten runs either way.
- The state streams write a keep-alive, and the console drops a stream that
  stays silent and relists, so a manager that dies without closing its socket
  no longer freezes the console's view.
- The manager waits for the state server to accept its buckets instead of
  exiting while the cluster forms its quorum.
- An upgrade from `kube` imports every conversation with its runs and queued inputs,
  every signal, cooldown window, receipt counter and adapter state into `nats` on the manager's first start, before it
  reports ready, and leaves the custom resources in place.
- A new NetworkPolicy admits the state server's client port from the manager
  alone, and its peer port from its own pods alone, where network
  restriction is enabled.
- A new chart-managed credential, the Secret `agentops-nats-credentials`,
  resolved explicit value, then existing Secret, then generation on install
  only — the same order as `adapterAuth`/`controlPlaneAuth`.
- A new `Signal` CRD and a publish/consume split on `POST /signal/inbound`.
  The endpoint validates, stores one `Signal` per admitted message and
  acknowledges. A separate consumer pool on the leader then claims it, spends
  cooldown, applies capacity and routes it, so a leader change or a crash
  loses and duplicates nothing. Each `Signal` records a per-claimant routing
  workflow and a roll-up phase.
- An optional per-message `signalId` on a normalized signal. A re-send with
  the same `signalId` is stored once. Every shipped signal adapter now sends
  one.
- Six chart values bound the queue: `signalConsumerConcurrency`,
  `signalRetryDeadline`, `maxSignalsPerSource`, `signalTtlRouted`,
  `signalTtlDropped` and `signalTtlFailed`.
- The console's read-only signals view, with the per-claimant routing detail,
  reached from the Configuration pages.
- Input origin `manager`, for an input the manager appends under a rule of its
  own. Today only the corrective input, named `move-per-turn`. The console
  attributes it to the manager.
- `status.inflight.moved` on a Conversation, written by the manager's own
  verb handlers and read when a run completes.
- A new `/state/*` HTTP surface: `GET /state/conversations`,
  `GET /state/conversations/{name}`, `GET /state/conversations/stream`,
  `GET /state/signals` and `GET /state/signals/stream`. The one door onto
  Conversations and Signals for a reader that is not a reconciler.
- A new CRD field, `spec.stateAccess` (default `false`), on `ChannelAdapter`
  and `SignalAdapter`. Grants that adapter's own derived token the state
  read surface above. Silence grants nothing.
- A new values key, `stateReadAuth.{secretName, existingSecret, token}`, the
  credential guarding `/state/*` for a caller that is not an adapter —
  today, housekeeping. Generated the same way as `adapterAuth` and
  `controlPlaneAuth`, and refused at render if it equals either.
- A new command bus, `platform/manager/internal/commandbus/`, independent of
  the state store: accepts work durably, runs it later on any replica, and
  records what became of it. Two backends, `nats` and `memory`, pass one
  conformance suite and bench.
- A new `commandBus.backend` values key (default `nats`). By default the
  bus shares the state store's NATS server and credential, so nothing is
  added or configured. `commandBus.nats.enabled: true` renders a dedicated
  three-server bundle (`commandBus.nats.*`) and `commandBus.nats.url` points
  at an external one, each independent of `stateStore.backend`. `memory` is for
  tests and local development, refused above one manager replica.
- A new read-only surface: `GET /state/tasks` (per-queue statistics),
  `GET /state/tasks/{id}`, `GET /state/tasks/stream` and
  `GET /state/dead-letters`, on the existing `/state/*` token scheme.
- Every channel adapter now takes an outbound op in three steps: a read that
  changes nothing, an acknowledgement that hands it over, and a report. See
  the breaking change below. The channel operations endpoints are
  `GET /channel/ops`, `POST /channel/ops/{id}/ack` and
  `POST /channel/ops/{id}/done`, and any manager replica answers each. They
  used to proxy to the leader.
- A new endpoint, `GET /channel/ops/stream`, for receipt-only adapters (the
  console): the ops pushed over one server-sent-events connection in queue
  order. It only reads. After a reconnect it pushes again exactly what was
  never acknowledged, with no cursor. The console consumes it, so a dropped
  connection or a rollout no longer leaves it stale until a refresh.
- Two chart values for the channel delivery contract:
  `commandBus.channelReceiptAdapters` (default `[console]`) and
  `commandBus.deliveryTtl.{stable,ephemeral,topic,deleteConversation}`
  (default 10m, 2m, 5m and 5m). They render `CHANNEL_RECEIPT_ADAPTERS` and
  `CHANNEL_DELIVERY_TTL_*`.

### Changed

- A finished `Signal` now expires through the state store: the write that makes
  its phase terminal stamps an expiry (under `kube`, the same expiry annotation
  a conversation carries), and the store's sweep removes it. This replaces the
  consumer's conditional delete and requeue. The TTL values are unchanged.
- Deleting a `SignalSource` now releases its `Signal`s and cooldown window
  through the manager instead of relying on the owner-reference cascade. The
  outcome is the same, except that a source deleted and recreated under one
  name may still lose its new incarnation's signals and window to a narrow
  race, pending the departed-identity release tracked as task 6.9.
- A source's `receivedTotal` and `lastReceived` counters are now written
  through the state store too, so no manager state is left outside it. Under
  `kube` the fields and their values are unchanged.
- An adapter's own cursor (`/channel/state`, `/signal/state`) is now written
  through the state store too. Under `kube` it is the same
  `agentops.dev/adapter-state-<key>` annotation, byte-identical, so an
  adapter upgraded across this change reads back what it wrote before.
- The housekeeping job now lists conversations through the manager's
  `/state/*` surface, never the Kubernetes API, and **holds no RBAC at all**.
  It needs `MANAGER_URL` and `STATE_READ_TOKEN` reachable, both now
  projected by the chart automatically. A release with
  `global.agentops.networkPolicy.enabled: true` must admit it on the
  manager's NetworkPolicy, which this chart version does unconditionally —
  no values change needed.
- The console now reads Conversations and Signals through the same surface
  instead of a Kubernetes watch. Its `ChannelAdapter` now declares
  `spec.stateAccess: true`, so its derived adapter token opens `/state/*`
  (not the `stateReadAuth` credential housekeeping uses). Its Role no longer
  grants either kind.
- A re-sent `signalId` whose earlier signal has expired but is not yet swept
  (up to the sweep period, 30 seconds) is now stored, not acknowledged as a
  duplicate and dropped.
- The per-source cooldown cache no longer keeps a source whose window could not
  be read, so the next signal reads it again instead of running on an empty
  window.
- The manager now reaches `Conversation`, `ConversationInput` and `Signal` through a state
  store contract. There is **no upgrade step and no CRD change**. The objects
  are byte-identical and `kubectl get conv` is unchanged.
- Behaviour under `kube`: the manager's read of a single conversation now goes
  to the Kubernetes API server instead of its informer cache, so a write's
  compare-and-swap never races a stale copy. Listings stay cached. Expect more
  API server reads.
- A closed or evicted conversation's pod and ConfigMap are now deleted by the
  manager explicitly. The owner reference remains, but nothing depends on
  garbage collection.
- The signal adapter specification moves to **2.3.0**. The `200` response is
  now `{"queued": n}`: the `conversations` field is withdrawn, and no routing
  outcome appears on it (`API-2` is replaced). A `5xx` asks for a re-send
  (`API-3`). No shipped adapter read the withdrawn field, so none stops
  conforming.
- The signal adapter specification moves again to **2.3.1**, wording only:
  `API-7` says the manager's per-phase TTL expires a terminal `Signal`, where
  it said the TTL deletes it. Behaviour is unchanged.
- The signal adapter specification moves again to **2.4.0**.
  `POST /signal/inbound` now accepts, then processes: the success status
  moves from `200` to `202`, and gains `invocationId` and `taskIds`, one per
  admitted signal (`API-2`, `API-3` replaced). `queued` now means accepted,
  not stored. No shipped adapter checks for exactly `200`, so none stops
  conforming, and every shipped adapter's claimed version moves to `2.4.0`
  in this same change.
- A machine signal arriving at a full conversation backlog now waits as
  `Pending` and routes when it drains. A chat message is still declined at
  once and told on its surface.
- An addressed conversation adopts the `initiationId` as its
  `conversationId`, like every other claimant.
- A Coordinator root's turn must end in a move: `invoke`, `escalate`, `close`
  or an answer to a person. A succeeded root run that made none of them and
  answered no person is handed back once as an input, then escalated on the
  second consecutive miss. The manager only refuses an undecided turn and
  never picks the move. See [concepts](concepts.md#every-root-turn-ends-in-a-move).
- A Coordinator root's work unit is framed as coordination, without the
  checkout and role-file framing a repository agent gets. The profile's
  `systemPrompt` is appended as before.
- `runtime-claude` offers the model only the built-ins its allowlist grants.
  A route granting none sees none. Per-call enforcement is unchanged.
- The `aops` tool descriptions say which tools are moves and which are reads.
- A cascading close closes descendants before the ancestor.
- **BREAKING (semantic): `close`, `exit`, `reopen`, `delete`, `reset-context`
  and `escalate` now mean accepted, not performed.** `POST
  /channel/conversations/{name}/reset-context` moves from `200` to `202`.
  Every other converted endpoint keeps its existing status and gains
  `invocationId`/`taskIds` in its body. A caller that needs the outcome
  reads `/state/tasks/{id}`.
- `delete` now cascades deepest-first as one task per conversation, instead
  of one request walking the whole subtree inline.
- A reopen naming a conversation with a missing profile, and a
  `/coordinate/close` outside its caller's widened bound, used to answer
  `409`/`403` immediately. Both now accept and the task dies with
  `precondition_failed` or `forbidden`.
- **BREAKING (channel adapters): a channel adapter reads, acknowledges, then
  reports.** `GET /channel/ops` no longer takes the op. `POST
  /channel/ops/{id}/ack` hands it over, after which the manager never sends it
  again and a delivery TTL starts. `POST /channel/ops/{id}/done` reports done,
  or failed with an `error`. An op with no report by its TTL is failed by the
  manager, and a failure is final. The `reclaimAfterSeconds` field and the
  claim window are removed. The channel adapter specification moves to 2.0.0.
- A channel op's failure is final, not retried by the manager. What is still
  owed is derived again from the conversation after a cool-off.
- Every command-bus queue is an append-only log. A message that succeeded is
  removed, and one never consumed is kept 7 days. Dead letters are kept in a
  log of their own (7 days, 10000 records).
- `status.threads[].claim` is no longer written. The command bus's own
  dedup makes the reconciler-level dispatch claim unnecessary. A value a
  pre-upgrade record still carries is ignored, never trusted.
- `POST /signal/inbound` now accepts, then processes, like every other
  converted endpoint. It validates, applies the source's
  `attributeFilters`, durably enqueues one `ingest-signal` task per
  admitted signal on its own queue, `in.signal`, and replies `202`. The
  `in.signal` consumer then answers an in-place chat command, or creates
  the `Signal`, with the bus's bounded retry and dead-letter record. No
  adapter needs to change.

### Fixed

- A change the state feed reported could be skipped for good on a three-server
  state store, because a follower that had not applied a write yet could
  answer the read of its record. Reads now go to the stream leader.
- The manager's liveness probe no longer kills it while a slow state server
  elects a leader. The pod now has a startup probe of up to five minutes.
- A non-leader replica that cannot reach the leader keeps the request body for
  its own handler.
- A chat message whose conversation cannot be read is refused for retry
  instead of dropped.
- The console waits out a refused connection to the manager for a few seconds
  instead of failing the call, so a message or a close typed while the manager
  rolls is no longer lost.
- A state-store feed opened without a resume point no longer skips what is
  written after the server resets its consumer. The reconciler could miss new
  conversations for good, leaving them with no status and no pod.
- The manager's start-up against a state server that is still forming its
  cluster no longer spends the whole two-minute wait on one request the server
  never answers. Each attempt is bounded and retried.
- A changed `nats.replicas` leaves the existing buckets as they are and logs
  the difference. It no longer re-replicates a live bucket.

### Upgrade

**BREAKING: the default state backend changes to `nats`.** Helm never
upgrades an existing CRD, so apply the new and changed ones with the chart
before `helm upgrade`:

```sh
kubectl apply -f chart/crds/
```

```powershell
kubectl apply -f chart/crds/
```

This adds the `Signal` CRD, one Conversation field and one enum value.
Adapter and manager upgrade in either order: an older manager ignores
`signalId`. An adapter that reads `conversations` from the response, if you
wrote one, must stop.

An upgrade that can read the cluster and finds no `agentops-nats-credentials`
Secret and no explicit value fails the render. The error names the Secret and `nats.auth.existingSecret`.

The new manager starts and finds the empty `nats` buckets and the `kube`
records. The replica that wins the leader lease imports them and reports
ready once the import finishes.

Verify through the console or `/state/conversations` before trusting it.
Then delete the old custom resources yourself — the import never does:

```sh
kubectl -n agent-ops delete conversations,conversationinputs,signals --all
```

```powershell
kubectl -n agent-ops delete conversations,conversationinputs,signals --all
```

**Pin the old behaviour instead** with `stateStore.backend: kube` if you rely
on reading conversations through the Kubernetes API.

**Rollback loses what `nats` received after the upgrade.** Setting
`stateStore.backend` back to `kube` and upgrading again does not copy
anything written to `nats` since the first upgrade — every conversation
opened or continued after it is lost. Snapshot (`nats stream snapshot`)
first if that matters.

**BREAKING: `close`, `exit`, `reopen`, `delete`, `reset-context` and
`escalate` now mean accepted, not performed.** A caller that read a `200`
or a `202` body as confirmation the work finished must instead read
`/state/tasks/{id}` for the outcome, using the `taskIds` the same response
now also carries.

**BREAKING: upgrade every channel adapter image together with the manager.** The wire contract of `/channel/ops` changed. An adapter that never calls the acknowledgement is offered the same op forever and delivers nothing.

The shipped `channels/telegram` and the console move with this release. A hand-built adapter follows the [channel adapter specification](contracts/channel-adapter.md), 2.0.0.

With the state store on `nats` (the default), the command bus shares its three-server bundle and credential, adding nothing to render. With the `kube` store it renders its own three-server bundle, three more pods and volumes.

Pin `commandBus.backend: memory` on a single manager replica to avoid them, at the cost of losing every accepted task across a restart.

**Rollback** is the same shape as the state store's own: set
`commandBus.backend: memory` on one replica, or roll back the chart.
Accepted but unprocessed tasks are lost either way.

The queue log starts empty on first install. Work owed at the moment of
upgrade is re-derived by the reconciler, exactly as after any restart
today.

An install that ran a pre-release build of the command bus holds KV buckets
named `tasks`, `ids` and `dead` (under the bus's scope prefix) on its NATS
server. The release reads none of them, and they may be deleted. Its streams are
`cmdbus_log` and `cmdbus_dead`.
