## Repository map

**A DIRECTORY IS A COMPONENT, AND ITS PATH IS AN IMAGE NAME.** One
container, one directory, grouped by runtime role.

| Group | Holds | Type |
|---|---|---|
| `platform/` | `manager` `console` `housekeeping` `context-sync` `egress-proxy` `mcp-aops` `mcp-pulse` `input-consumer` `workspace-sync` | product components |
| `runtimes/host/` | `node` `go` | the `runtime-host` library, NOT components: excluded from discovery by path |
| `runtimes/` | `claude` `claude-cli` `ollama` `copilot` `pi` | client side of the work contract |
| `signals/` | `cron` `alertmanager` `k8s-events` `ha` `pulse` `telegram` | push to `/signal/inbound` |
| `channels/` | `telegram` | serve `/channel/*` |
| `gateways/` | `telegram` | no agent-ops contract |
| `test/` | `stubruntime` `fakebotapi` `fixtures` | NOT components — excluded by `components.sh`, asserted by test |

- **`runtimes/host/`'s two copies are reached, never copied.** The Node copy
  reaches its runtimes through a named build context. The Go copy is a local
  module (its own `go.mod`), reached by `replace` and by that same named
  context for the Docker build.
- **PATH = PUBLISHED IDENTITY.** Plural group → singular prefix, singular
  group → nothing: `signals/cron`→`agentops-signal-cron`,
  `platform/console`→`agentops-console`. `.github/components.sh` derives
  and asserts uniqueness — moving a directory renames a published image.
- **THE GROUPING ABOVE IS NOT A NAMESPACE.** `platform/` groups by runtime
  role, not by where a release puts the workload. See `invariants.md`'s
  placement rule.
  - `platform/housekeeping/`'s CronJob runs in CONVERSATIONS, beside the
    claims it mounts.
  - `platform/context-sync/` and `platform/egress-proxy/` run in
    CONVERSATIONS, sidecars inside the runtime pod.
  - `platform/input-consumer/` runs in CONVERSATIONS too, the runtime pod's
    own queue-consuming container, beside the harness it starts.
  - `platform/workspace-sync/` runs in CONVERSATIONS too, the runtime pod's
    own init container, populating `/workspace` before the runtime starts.
  - Every other `platform/` component stays in CONTROL.
- **BUILD CONTEXT IS THE DIRECTORY.** `COPY ../shared` cannot work. `-f`
  lets 13 components share one Dockerfile while building only from their own
  dir. An own Dockerfile always wins — `manager`, `console`, `egress-proxy`,
  `workspace-sync` and all five `runtimes/*` are the nine today. Shared
  binary path is `/app`, forced.
- **Self-contained modules** — stdlib only, nothing outside
  `platform/manager/` imports its `api/`/`internal/`.
- **`test/` is excluded from discovery** (`-not -path`) — its two images
  would otherwise publish. Suites live in the manager's module
  (`test/conformance`, `test/system`, build-tag gated).
- **Exactly one `docs/`, at the root** — anything resolving a path there
  must ASSERT it exists, never create it.
- **Count from the repo**: `.github/components.sh images`/`modules`.

### `platform/manager/` — the operator

Own Go module, the only one with dependencies.

| Path | Holds |
|---|---|
| `api/v1alpha1/` | CRD types + deepcopy. CRD YAML in `chart/crds/` |
| `cmd/manager/main.go` | wiring: reconciler, httpapi, chat, env config |
| `internal/ingest/` | `initiationId` cooldown, no grouping or signature derivation |
| `internal/runtimepod/` | runtime pod builder |
| `internal/addressing/` | `/<pipeline> <task>` parsing, one segment, no `:<agent>` override |
| `internal/controller/` | Conversation/ChannelAdapter/SignalAdapter/Channel/SignalSource/Pipeline reconcilers, admission gate (FIFO, idle eviction), close-topics finalizer |
| `internal/httpapi/` | `/work`, `/channel/*`, `/signal/*`. NO origination endpoint (`POST /task` deleted) |
| `internal/chat/` | Provider/Registry, OpQueue (`ensure-topic`\|`send`\|`close-topic`\|`delete-conversation`), Router. `OpQueue` is bus-backed over one `out.<channel>` queue per Channel, never its own in-memory queue. `FanOutThread` is the one fan-out point. `Read`/`Acknowledge`/`Complete` are the adapter-facing get, ack, done contract |
| `internal/dispatch/` | input → work-unit, `templates/format.md` is the mandatory output format |
| `internal/commandbus/` | accept-and-run-later contract, independent of `internal/state` — `conv`/`in.signal`/`out.<channel>` queues, closed error-code vocabulary. `nats` (JetStream messages, task records in a key-value bucket, sequential convoy queues) and `memory` backends, `conformance/` the suite both pass. Only `commandbus/nats` and `internal/state/nats` may import `nats.go`. `consumer/` the generic claim-handle-settle pool `conv`/`in.signal` run on, and in-process channel providers: it bounds each message by a handler timeout and renews its lease while the handler runs. `out.<channel>` is a hand-over queue (`Peek`/`Acknowledge`, a delivery TTL, no bus retry) read by adapters over `/channel/ops` |
| `internal/mcpcompile/` | bound MCPConfigs → `mcp.json`. Raw hand-written `mcp.json` is EXCLUSIVE |
| `internal/state/` | the GENERIC state contract — `Collection[T]`/`Expiring[T]`/`Appended[P,T]`/`Blobs`, one closed inventory `Stores` (conversations, runs, signals, cooldowns, receipts, adapter state, blobs). `kube/` and `nats/` the shipped backends, one generic constructor (`kube.Open[T]`/`OpenStores`) over per-kind layouts. `conformance/` the suite every backend passes to exist (and the bench), walked once per field of `Stores`. The manager reaches every kind of state through it, never the Kubernetes client directly |
| `internal/integration/` | envtest suite, real API server, no kubelet |
| `config/samples/` | example CRs only |

### Runtimes

| Runtime | Is | Key fact |
|---|---|---|
| `runtimes/claude/` | reference `AgentRuntime`, Node + `@anthropic-ai/claude-agent-sdk`, in-process | GENERIC — no domain tooling, what an agent reaches is WIRING. Holds one vendor session open across a pod's work units, the only shipped runtime taking `runtime-session-reuse`'s freedom |
| `runtimes/claude-cli/` | today's per-unit `claude` CLI spawn, moved verbatim out of `runtimes/claude/` | off by default, same pattern as `ollama`/`copilot`. No live session — `--allowedTools`/`--permission-mode dontAsk`, unchanged |
| `runtimes/ollama/` | the harness IS the runtime, Go, own loop/tools/transcript | `ollama.go` is the only vendor-aware file. Gate applies ONCE before the request — `Bash(kubectl:*)` grants nothing, never widens |
| `runtimes/copilot/` | vendor owns tool vocabulary, Node + copilot-sdk | `vocabulary.js` is the boundary — `Bash(kubectl:*)` ENFORCED per call (opposite of ollama, each enforces what it can) |
| `runtimes/pi/` | vendor SDK in-process, Node + `@earendil-works/pi-coding-agent` | same posture as `claude` — a per-invocation `tool_call` hook, deny by default, never a flag. The vendor's `pi-mcp` package is the one MCP extension bridging a second vendor's tool registration into the agent-ops contract |

`runtimes/pi` is ON by default and the chart's default runtime, and `runtimes/claude`
is on beside it. The other three are optional bundles under `chart/charts/<name>/`, off by default.

### Signals and channels

| Component | Is |
|---|---|
| `channels/telegram/` | reference channel adapter. Does NOT poll — receives router-pushed updates. Holds NO Telegram credential (chat-ops-broker-telegram-gateway) — every Bot API call is issued through `gateways/telegram/`'s relay |
| `gateways/telegram/` | the ONLY getUpdates consumer — not an adapter, emits no signals. Now the SOLE holder of the bot credential, inbound AND outbound: `POST /telegram/call/{method}` relays `channels/telegram/`'s composed calls to the real Bot API |
| `signals/telegram/` | chat origination adapter, holds no credentials |
| `signals/cron/` | reference signal adapter, 5-field cron parser |
| `signals/alertmanager/` | webhook adapter, standard Alertmanager payload (renamed from `signal-vmalertmanager`, `register.go` keeps `VMAlertmanagerConfig`) |
| `signals/ha/` | Home Assistant adapter, polls `system_log/list` every 15s. `initiationId` keys on source+integration once dwelled, on the record's own identity before |
| `signals/k8s-events/` | cluster Events adapter, in-cluster `net/http`, no client-go — `initiationId` keys on the workload, resolved through owner references |
| `signals/pulse/` | Pulse webhook adapter — registers its own webhook through Pulse's API, verifies signed deliveries, `initiationId` from alert id + start time by default |

### Beside a conversation

| Component | Is |
|---|---|
| `platform/housekeeping/` | disk GC CronJob, PHASE-BLIND listing (a closed conversation still has a CR). Lists over the manager's `/state/conversations`, never the Kubernetes API — no RBAC, no mounted ServiceAccount token |
| `platform/egress-proxy/` | tool-access wall inside the runtime pod — the wall for an agent that doesn't cooperate with `--allowedTools` |
| `platform/context-sync/` | context sidecar, atomic generations + `current` symlink |
| `platform/input-consumer/` | the per-pod queue consumer: `GET /work`, `POST /run`, renew, timeout, `/work/done` or `/work/failed`, idle exit. One image for every runtime |
| `platform/mcp-aops/` | thin MCP client forwarding `AOPS_MCP_TOKEN` — decides nothing, the MANAGER enforces every verb |
| `platform/mcp-pulse/` | thin MCP server fronting Pulse's REST API, forwarding the caller's own bearer token unchanged — decides no scope of its own, Pulse's own response or refusal relayed verbatim |
| `platform/workspace-sync/` | init container populating `/workspace` before the runtime starts. Holds the only git credential a run ever touches — neither the runtime nor the manager clones or reads one |

### `platform/console/`

A ChannelAdapter that is ALSO the viewer, read-only watch of eleven
agentops kinds plus pods/deployments/cronjobs. **NO write path to the
Kubernetes API** — the only write anywhere is `POST /channel/inbound`.

Conversations and Signals are the two kinds it does NOT watch over
Kubernetes: it reads both through the manager's `/state/*` surface
instead, over its own `ChannelAdapter`'s derived token
(`spec.stateAccess: true`). Topology is THREE VIEWS (Model, Components,
Infrastructure) of one activity feed. `docs/console.md` owns the detail.
