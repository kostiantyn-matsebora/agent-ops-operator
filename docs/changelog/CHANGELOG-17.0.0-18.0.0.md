## [18.0.0] — 2026-10-25

- `manager` 0.61.0, `console` 0.40.0, `runtime-claude` 0.12.0,
  `runtime-claude-cli` 0.1.0 (new), `runtime-copilot` 0.2.1,
  `runtime-ollama` 0.1.3.
- `signal-alertmanager` 0.8.1, `signal-pulse` 0.2.0, `signal-ha` 0.4.3,
  `signal-k8s-events` 0.5.1, `signal-cron` 0.2.2, `signal-telegram` 0.6.7,
  `channel-telegram` 0.26.2.
- Bundles `prometheus` 0.2.2, `pulse` 0.2.0, `home-assistant` 0.2.2,
  `kubernetes` 0.4.1, `telegram` 0.5.2 — each ships the signal adapter it
  embeds, above. `claude-cli` 0.1.0 joins `claude`/`ollama`/`copilot` as a
  fourth optional runtime bundle.

### Added

- The adopter site carries a spec page per CRD under `/crds/<kind>/` — hand
  prose around a generated example instance and field table, with a CRDs
  sidebar group. The Introduction presents the model as a domain-model
  diagram, every kind on it linking its spec page. Sidebar groups are
  collapsible, the current page's group open.
- A published page for the reference runtime at `/runtimes/claude/`, first
  in the Runtimes sidebar group — the SDK bundle a fresh install runs on,
  beside the `claude-cli` compatibility bundle's page. The Integrations and
  Runtimes sidebar entries carry their marks.
- A normalized signal may carry an optional `severity` field — one of
  `critical`, `error`, `warning`, `info`. `POST /signal/inbound` validates
  it and refuses an unknown value with a `400` naming the four accepted
  values. Absent severity behaves exactly as before this field existed —
  not breaking for any adapter or manifest that sends none. No shipped
  adapter populates it yet.
- A new `/control-plane/*` HTTP surface on the manager, guarded by its own
  `controlPlaneAuth` token, for operational configuration going forward. It
  ships with one disposable placeholder CRD, `ControlPlaneProbe`, proving the
  surface end to end — see [contracts](../contracts.md#the-control-plane-contract)
  and [concepts](../concepts.md#controlplaneprobe).
- `SignalAdapter`/`ChannelAdapter` workloads carry `app.kubernetes.io/instance`
  (the CR name), on top of the unchanged `app.kubernetes.io/name`. Every
  instance of a given adapter kind used to render the same
  `app.kubernetes.io/name` with no instance label, so label-grouping tooling
  — a Cilium Hubble service map, Grafana, `kubectl get pods -l` — could not
  tell `cron` apart from `alertmanager`, or the console's own adapter from
  `telegram`.
- The [signal adapter specification](../contracts/signal-adapter.md) moves to
  2.2.0. It names the post-emit refractory window as the one carve-out from
  its no-dedup rule (`ADP-8`), and lists `signals/pulse` beside the other
  five shipped adapters. Additive — no adapter needs to change to stay
  conformant.
- `chart/charts/claude-cli/`, a new optional bundle (off by default, like
  `ollama`/`copilot`) running today's spawn-per-unit `claude` CLI — see
  [runtimes/claude-cli](../runtimes/claude-cli.md).

### Changed

**BREAKING: `runtime-claude` (the chart's default-eligible runtime) now
drives `@anthropic-ai/claude-agent-sdk` in-process instead of spawning the
`claude` CLI.** Its image no longer carries the CLI binary.

It holds one vendor session open across a pod's work units. It re-opens
that session only when the session-affecting configuration changes —
system prompt, MCP servers, `maxTurns`, cwd, or agent. See
[the runtime contract](../contracts/runtime.md).

#### Upgrade

An adopter who needs to keep running the CLI-spawning behavior must, in
order:

1. Enable the new bundle: `claude-cli.enabled=true`.
2. Point every Pipeline or Coordinator that should keep running CLI-driven
   `claude-code` at `runtimeRef: claude-cli`.
3. Decide which bundle holds `default: true` for routes naming no
   `runtimeRef` — the render fails unless exactly one does.

Conversations in flight keep their handle regardless of which component
serves them. Both resume from `runtimeContextId`.

**BREAKING: the Pulse signal adapter's default `initiationId` now folds in
the alert's start time, not just its Pulse-assigned id.** A `SignalSource`
served by `signal-pulse` gains `spec.config.correlationStrategy`, `"id"` or
`"id+startTime"`.

Pulse can reuse an alert id for what it calls a new occurrence. The new
default, `"id+startTime"`, opens a fresh conversation for that re-fire
instead of continuing an old one.

### Removed

- `docs/cr-reference.md` — the per-kind spec pages under `/crds/` replaced
  it. Every in-repo pointer moved with it.
- `docs/claude.md` — the published page at `/runtimes/claude/` replaced it.
  Every in-repo pointer moved with it.
- The landing page's animated presentation and its `ao-presentation` theme
  component. The "How it works" tab shows the generated readme-flow picture
  the README already carries.

### Fixed

- Every agent runtime (`claude`, `ollama`, `copilot`) now reports continuity
  truthfully — `continued` only when a context was actually resumed, never
  on a failed resume. A false `continued` claim used to record a recovery
  on the storage breaker that never happened.
- The `copilot` runtime now extracts `<brief>` from the agent's output, so
  `status.brief` updates instead of the block rendering in chat as a named
  section.
- The `ollama` runtime now sends MCP auth headers on HTTP MCP servers —
  dropped before, so an authenticated server (including `aops`) failed.
- The Telegram channel adapter's in-process retry budget is now per
  operation, not per transport call, so a chunked or multi-call send can no
  longer exceed the manager's reclaim window and double-post.
- A console send carrying no thread id is now visible on the channel's
  general feed, instead of completing as success with nothing to show for
  it.
- **`signal-pulse`: a rotated signing secret now heals the registered
  webhook on its own.** Before, every delivery after a rotation was refused
  `401` until the webhook was re-registered by hand.
- `signal-pulse`: the `404` for an unmatched source now names the source.
- `signal-alertmanager` and `signal-k8s-events`: a degraded registration now
  points at `spec.serviceAccountName`, not a field the CRD no longer has.
- `signal-alertmanager`: a malformed `register:` block now degrades to a
  manual-registration message naming the parse problem. It used to fail
  silently.
- `signal-k8s-events`: a relist pass that hits its batch cap now reports the
  clip on the source's Ready condition. It used to skip the remaining events
  without a trace.
- `signal-k8s-events`: a suppression rule shadowed by an earlier one now
  surfaces as a warning on the source's Ready condition.
- `signal-k8s-events`: a mute window now reports its close even when the
  lane has gone quiet, with a count of zero.
- **`signal-k8s-events`: an unreadable object cache now fails OPEN.** A pod
  whose health cannot be read at the close — the cache has not synced, or its
  pod reads are denied — is emitted, marked unverified in its payload. It
  used to be dropped unless it was still recurring.
- **`signal-ha`: an unreadable system log now fails OPEN.** A record still
  failing when the log becomes unreadable is emitted, where it used to be
  dropped as churn. Expect MORE signals during a Home Assistant outage, not
  fewer — that is the specification's fail-open rule working.

### Security

- **`signal-pulse`: a configured `signingSecret` is now enforced on every
  delivery, whether or not the adapter registered the webhook itself.** A
  source whose `baseUrl`/`webhookUrl` was absent, incomplete or invalid used
  to accept unsigned posts. A hand-registered Pulse presenting the same
  secret now verifies exactly as an adapter-registered one does.

### Upgrade

To keep the previous, id-alone behavior, set `correlationStrategy: id` on
each `SignalSource` served by `signal-pulse`. The chart value is
`signal.defaultSource.correlationStrategy` in the `pulse` bundle.

Helm never upgrades an existing CRD. Run
`kubectl apply -f chart/crds/` before `helm upgrade` to pick up the new
`ControlPlaneProbe` CRD, or the `/control-plane/*` surface's handlers fail
against a kind the cluster does not have.

## [17.0.0] — 2026-10-18

- `manager` 0.60.0, `console` 0.39.1.
- `signal-alertmanager` 0.8.0, `signal-pulse` 0.1.1, `signal-ha` 0.4.2,
  `signal-k8s-events` 0.5.0, `signal-cron` 0.2.1, `signal-telegram` 0.6.6,
  `channel-telegram` 0.26.1.
- Bundles `prometheus` 0.2.1, `pulse` 0.1.1, `home-assistant` 0.2.1,
  `kubernetes` 0.4.0, `telegram` 0.5.1 — each ships the signal adapter it
  embeds, above.

### Changed

**BREAKING: a signal names its own correlation id now, instead of the
manager computing one from labels.** Every `POST /signal/inbound` signal
carries `initiationId`, replacing `fingerprint`. The manager routes a
recurrence by comparing it against an open conversation's `conversationId`
— pure equality, never a derived grouping key.

- `SignalSource.spec.grouping` (`signatureLabels`, `windowDays`,
  `cooldownHours`) is GONE. The one surviving knob is a top-level
  `spec.cooldownHours` (default 6).
- `Conversation.spec.signature` and the `agentops.dev/signature-hash` label
  are GONE, replaced by `spec.conversationId` — the adopted `initiationId`,
  opaque, written once at creation.
- **Every shipped adapter mints or propagates its own id**: Alertmanager
  uses the webhook's own `groupKey`, Pulse its alert id, Home Assistant
  `<source>@<integration>`, Kubernetes Events `<source>@<namespace>/<workload>`
  (dropping the event's reason and the pod name from the key), cron the
  source's own job identity, `signal-telegram` a fresh mint per
  general-surface message (deterministic from the update id, so a replay
  converges), and the console a fresh mint per new task with verbatim
  propagation on continuation. A thread reply's continuation travels
  `channel-telegram`'s own path (`POST /channel/inbound`), correlated by the
  binding's `conversationId` rather than a propagated `initiationId`.
- `/channel/ops` and every outbound op now carry `conversationId` alongside
  the thread it binds (additive, `docs/contracts/channel-adapter.md` 1.1.0).
- A reopen is refused while another OPEN conversation already carries the
  same `conversationId` for that pipeline, naming the successor.

See [the signal adapter specification](../contracts/signal-adapter.md) (now
2.0.0) for the full shape.

### Upgrade

**Apply the CRDs before you upgrade** — `SignalSource.spec.grouping` and
`Conversation.spec.signature` are removed fields, and Helm never upgrades an
existing CRD:

```sh
kubectl apply -f chart/crds/
```

**A 1.x signal adapter posting `fingerprint` instead of `initiationId` gets
a `4xx`, not a silent drop.** There is no synthesis and no fallback — update
every custom adapter to mint or propagate `initiationId` before you upgrade
a production install. A shipped bundle adapter already does this at 17.0.0.

A `SignalSource.spec.grouping` value left in your own manifests is simply
unread after the CRD upgrade — move any non-default `cooldownHours` you set
under `grouping` to the new top-level field.
