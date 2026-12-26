## Repository map

**A DIRECTORY IS A COMPONENT, AND ITS PATH IS AN IMAGE NAME.** One
container, one directory, grouped by runtime role.

| Group | Holds | Type |
|---|---|---|
| `platform/` | `manager` `console` `housekeeping` `context-sync` `egress-proxy` `mcp-aops` | product components |
| `runtimes/` | `claude` `claude-cli` `ollama` `copilot` `pi` | client side of the work contract |
| `signals/` | `cron` `alertmanager` `k8s-events` `ha` `pulse` `telegram` | push to `/signal/inbound` |
| `channels/` | `telegram` | serve `/channel/*` |
| `gateways/` | `telegram` | no agent-ops contract |
| `lib/` | `cqrs` `cqrs-command` `cqrs-query` `cqrs-http` `cqrs-command-nats` `cqrs-test` `cqrs-ctrlruntime`, the contract clients, helper libs | shared libraries, NOT components |
| `test/` | `stubruntime` `fakebotapi` `fixtures` | NOT components — excluded by `components.sh`, asserted by test |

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
  - Every other `platform/` component stays in CONTROL.
- **BUILD CONTEXT IS THE DIRECTORY.** `COPY ../shared` cannot work. `-f`
  lets 9 components share one Dockerfile while building only from their own
  dir. An own Dockerfile (`manager`, `console`, `egress-proxy`,
  `runtime-claude`) always wins. Shared binary path is `/app`, forced.
- **Self-contained modules** — a component imports only its own tree and
  `lib/`, never another component. Nothing outside `platform/manager/`
  imports its `api/`/`internal/`. The `lib/` contract clients re-declare the
  wire types they speak, never import them. A `lib/` module is a shared
  library, consumed through a tagged `require` and, for local work, `go.work`.
- **`test/` is excluded from discovery** (`-not -path`) — its two images
  would otherwise publish. Suites live in the manager's module
  (`test/conformance`, `test/system`, build-tag gated).
- **Exactly one `docs/`, at the root** — anything resolving a path there
  must ASSERT it exists, never create it.
- **Count from the repo**: `.github/components.sh images`/`modules`.

### `platform/manager/` — the operator

Own Go module, the only one with dependencies.

Six modules in five layers, a kernel and a foundation beneath them, and a composition on top. `layering.md` owns the rules and `layering.json` is the one table.

| Path | Holds |
|---|---|
| `api/v1alpha1/` | CRD types + deepcopy. CRD YAML in `chart/crds/` |
| `cmd/manager/` | the composition: `main.go`, `foundation.go` (the shared mechanics), `modules.go` (the six modules, in order), `env.go` (env config) |
| `cmd/manager/httpapi/` | the HTTP edge: `/work`, `/channel/*`, `/signal/*`, `/state/*`, the leader proxy. NO origination endpoint (`POST /task` deleted). Routes decode and send a command or run a query, and hold no rule |
| `internal/kernel/` | what every module shares and no module owns: ids, errors, the namespace pair, runtime names. No HTTP, Kubernetes or NATS |
| `internal/foundation/` | generic mechanics with no domain: `state` (below), `inputqueue`, `reconcilers`, `httpmux`, `adapterkit`, `capspec`, `claimants`, `cachescope`, `control-plane`, `activity`, `metrics`, `iconfetch`, `iconsync`, `module` |
| `internal/foundation/state/` | the GENERIC state contract — `Collection[T]`/`Expiring[T]`/`Appended[P,T]`/`Blobs`, one closed inventory `Stores`. `kube/` and `nats/` the shipped backends, `conformance/` the suite every backend passes. The conversation, run, blob and adapter-state records are foundation-shared, and the manager never reaches state through the Kubernetes client directly |
| `internal/wiring/` | Pipeline, AgentCapability, AgentProfile and the wiring CRs. `domain/addressing` parses `/<pipeline> <task>` (one segment, no `:<agent>` override), `domain/capability` resolves capabilities, `domain/configschema` checks Channel config |
| `internal/signals/` | SignalSource and SignalAdapter, `/signal/inbound`, the `initiationId` cooldown, no grouping or signature derivation. Owns the `Signals`, `Cooldowns` and `Receipts` stores |
| `internal/channels/` | Channel and ChannelAdapter, the provider registry, the `out.<channel>` hand-over queue, `FanOutThread` (the one fan-out point) and the adapter-facing `Read`/`Acknowledge`/`Complete` contract |
| `internal/coordination/` | Coordinator, `invoke`, the cycle check and the per-level budgets |
| `internal/runtimes/` | AgentRuntime and the runtime pod. `handler/runtimepod` is the pod builder and `handler/mcpcompile` turns bound MCPConfigs into `mcp.json` (raw hand-written `mcp.json` is EXCLUSIVE) |
| `internal/conversations/` | the Conversation reconciler, admission gate (FIFO, idle eviction), close-topics finalizer, `/work` claim and settle, the pools and the storage breaker. `handler/dispatch` turns an input into a work unit (`templates/format.md` is the mandatory output format). `handler/conversationtask` holds the per-verb typed commands and pure handlers, with no verb switch |
| `internal/<module>/` layers | `contract` (plain data another module may import), `domain` (pure rules), `store` (the storage edge), `handler` (one use case each), `trigger` (the door), and a root package that composes them |
| `internal/integration/` | envtest suite, real API server, no kubelet |
| `test/modtest/` | the module start test: a module composes alone, and an absent module refuses |
| `config/samples/` | example CRs only |

### `lib/` — the shared libraries

| Module | Is |
|---|---|
| `cqrs` | base contracts, shared by every processor |
| `cqrs-command` | the command processor — sync `Send` and async `Post`, its `Transport`, `command.Accept`, the conformance suite and the `memory` backend |
| `cqrs-query` | the query processor |
| `cqrs-http` | HTTP and SSE bindings, `Async`/`AsyncBatch` accept |
| `cqrs-command-nats` | the JetStream `Transport`. Only it and `internal/foundation/state/nats` import `nats.go` |
| `cqrs-test` | the test harness |
| `cqrs-ctrlruntime` | the controller-runtime binding |
| `baseclient`, `managerclient`, `channelclient`, `stateclient`, `mcpclient`, `workclient` | one client per contract over a shared base |
| `env`, `sleep`, `log`, `emitcap`, `pending`, `selfexclude`, `mcpserver` | generic mechanics a component must not re-implement |

- A component is domain handlers plus a thin trigger.
- A sync command or query is a pure `func(C)(R, error)` handler.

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
| `platform/mcp-aops/` | thin MCP client forwarding `AOPS_MCP_TOKEN` — decides nothing, the MANAGER enforces every verb |

### `platform/console/`

A ChannelAdapter that is ALSO the viewer, read-only watch of eleven
agentops kinds plus pods/deployments/cronjobs. **NO write path to the
Kubernetes API** — the only write anywhere is `POST /channel/inbound`.

Conversations and Signals are the two kinds it does NOT watch over
Kubernetes: it reads both through the manager's `/state/*` surface
instead, over its own `ChannelAdapter`'s derived token
(`spec.stateAccess: true`). Topology is THREE VIEWS (Model, Components,
Infrastructure) of one activity feed. `docs/console.md` owns the detail.
