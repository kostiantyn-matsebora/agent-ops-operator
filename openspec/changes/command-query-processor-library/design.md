## Context

See `proposal.md` for the why. These are the facts the decisions rest on.

| Fact | Where |
|---|---|
| The repo has 16 Go modules. 14 have no third-party dependency. Only `platform/manager` (73) and `runtimes/ollama` (8) have any | `go.mod` of each, from `.github/components.sh modules` |
| Each component builds from its own directory. No Dockerfile shares code from another directory, and no `go.mod` has a `replace` | the Dockerfiles and `go.mod` files |
| The Bus is `platform/manager/internal/commandbus`. A Go module cannot import another module's `internal/` | the language |
| The Bus's routing is a function from a queue name to a mode: regular, convoy or hand-over | `internal/commandbus/nats/wm_pubsub.go` |
| The Bus already defines `Queue`, `Key`, `CommandID` and `Kind` as strings, a `SubmitRequest` with an untyped payload, a `Task`, and a closed `ErrorCode` set of seven codes | `internal/commandbus/commandbus.go`, `errors.go`, `task.go` |
| The console's list response already carries `limit`, `offset` and `total` | the console API |
| The convoy queue consumer pool depends on the `Bus` interface only | `internal/commandbus/consumer` |
| Watermill's `CommandBus.Send` returns only the publish error and has no query side | Watermill 1.5.3 `components/cqrs` |
| The manager serves about 46 routes in four auth domains and the coordinator routes | `internal/httpapi/server.go`, `coordinate.go` |
| The manager has nine reconcilers, thirteen runnables or leader-gated registrations, and three sweeps | `internal/controller`, `cmd/manager`, `orphansweep.go`, `commandbus/nats/sweep.go`, `state/nats/cascade.go` |
| Six signal adapters, the channel adapter and the console each hand-write a `manager.go` client with the same `do` helper | grep over `signals/`, `channels/`, `platform/console/` |
| A reasoned table lists what stays synchronous: `invoke`, `/work*`, the coordinator reads, adapter state and status, `/activity`, mark read | `async-operations` spec |

## Goals / Non-Goals

**Goals:**

- The Bus's asynchronous behaviour does not change.
- Sync or async is declared once, with the command, and the caller cannot override it.
- Every action is a command or a query, whatever triggers it.
- A reader can tell from a handler whether it changes state.
- The components share one library instead of one copy each.

**Non-Goals:**

- No change to the Bus's asynchronous behaviour, its task records or its backends.
- No event sourcing, and no outbox or inbox.
- No change to a route's wire shape unless a table row says so.
- No new transport.

## Decisions

### D1. The library's shape

One library, in a new `lib/` group, split by what each part needs.

| Part | Holds | Third-party dependencies |
|---|---|---|
| **Core** | the handler type, the registry, the routing, the command processor, the query processor, the `Bus` interface, the consumer pool, the `memory` backend, the conformance suite | none |
| **NATS backend** | the Watermill publisher and subscriber, the convoy queue controller and the records | Watermill and nats.go |

The two are separate Go modules. The core stays stdlib-only, so the 14 stdlib-only components can use it without gaining a dependency. Only the manager imports the NATS backend, as it is the only component that opens a bus.

Rejected: one module for both. Every component's `go.mod` would then list Watermill and nats.go, and `go mod download` would fetch them for 14 components that never use them.

### D2. How a component consumes the library

This is the first shared code in the repo, and each component builds from its own directory.

| Option | Verdict |
|---|---|
| **A. The library is a Go module with its own version, tagged `lib/<name>/vX.Y.Z`, and each component requires it** | **Chosen, subject to the spike** |
| B. Copy the library into each component by a generated step | Rejected. It is the copies we want to remove |
| C. One `go.mod` for the whole repo | Rejected. It ends the isolation every component has |

A local build in the repo uses a `go.work` file, which no Dockerfile reads. A release of the library means a tag and a bump in each consumer. That is a real cost, and the design accepts it.

**Spike result (task 1.2, verified).** Option A stands.

- The tag `lib/commandbus/v0.0.1` was pushed. `proxy.golang.org` served its zip, and the checksum database verified it.
- A throwaway image build of `signals/cron` from its own directory resolved the module inside the container, with no `go.work`.

Two findings the adoption must carry:

- The shared recipe `.github/docker/go-module.Dockerfile` copies `go.mod` but not `go.sum`. A component with a dependency needs `go.sum` in the image, so the recipe gains `COPY go.mod go.sum ./`.
- The core's `go` directive is a floor for every consumer: `go get` of a module requiring go 1.26 upgrades a go 1.23 consumer's directive. Adopting components bump their directive to the core's.

The committed `go.work` lists the library modules and the manager. CI's per-module runs find it and work in workspace mode, which tests the branch's own library code — the intended behaviour while a tag lags the branch.

### D3. The Bus moves out of `internal/`, unchanged

The Bus and its pool, backends and conformance suite move into the library as they are. The first move changes no behaviour. The existing conformance suite and tests are the proof, and they pass before and after.

### D4. The synchronous scenario is a mode of the Bus

Routing already maps a message type to a mode. **Sync** joins regular, convoy and hand-over. A command type is registered with its handler, and its routing says how it is delivered.

| Mode | Delivered by | The caller gets |
|---|---|---|
| Sync | the handler, in the calling process | the handler's result or refusal |
| Regular, convoy | the queue and the consumer pool, on any replica | accepted |
| Hand-over | the queue, read by an adapter | accepted |

A sync command does not touch the bus transport. A bus outage does not stop it.

The caller cannot choose the mode. A route's kind is fixed by what the route is. `invoke` stays synchronous for the reasons already in the `async-operations` spec, and those requirements need no change.

### D5. The query processor is separate

`Execute` takes a typed query, runs its one registered handler and returns the data. It has its own registry and its own types. A query handler is given no command processor, so it cannot send a command.

It is not part of the Bus. A query is not delivered, retried or recorded.

### D6. The unit is the action, and a trigger only calls a processor

An action is a command or a query. A trigger is whatever starts it. The trigger builds the request and calls a processor, and the handler does the work.

| Trigger | Examples | Calls |
|---|---|---|
| HTTP route | `POST /work/done`, `GET /state/conversations` | a command or a query |
| Reconcile loop | the nine reconcilers | a command, for example `ReconcileConversation{key}` |
| Sweep or timer | the orphan sweep, the bus sweep, a cron tick | a command |
| Queue message | an async command delivered by the consumer pool | the registered command handler |

A reconciler's controller-runtime `Reconcile` becomes the trigger. It calls the command and maps the result to a requeue. The reconcile logic does not change, since it is level-triggered and carries only a key. Leader election still gates the trigger.

### D7. The actions the manager's routes trigger

**The exact table is `docs/contracts/actions.md` (task 1.1), written from the tree as it is.** It supersedes the draft below, which named the surface before `/command/*`, the retired `/channel/*` routes, `/control-plane/*`, `/state/tasks*`, `/state/icons` and `/signal/threads` existed. The drift that matters:

- The async conversation verbs are `POST /command/conversations/{name}/close|reopen|delete|reset-context` (202) and `POST /signal/inbound` (202). The five `/channel/*` input routes are RETIRED (410, then 404) and perform nothing.
- `POST /command/conversations/read` is a sync command (200, per-entry outcomes).
- `POST /coordinate/close` and `/coordinate/escalate` answer 200 with `invocationId`/`taskIds`, not 202 — the wire shape predates the bus and stays.
- `POST /work/context` answers 204 with plain-text errors, not JSON.
- `PUT /control-plane/probes/{name}` is a sync command, `GET` is a query.

The draft, kept for the record:

| Kind | Routes | Mode |
|---|---|---|
| Command, async | reopen, delete, reset-context, `POST /channel/inbound`, `POST /signal/inbound` | an async mode. The reply means accepted |
| Command, sync | `POST /work/done`, `POST /work/context`, `POST /coordinate/invoke`, `/coordinate/close`, `/coordinate/escalate` | sync |
| Command, sync | `GET /work`, which claims an input and returns it | sync. The 30 second wait belongs to the HTTP trigger |
| Command, sync, small | `PUT /channel/state/...`, `PUT /signal/state/...`, the two status routes, `POST /channel/read`, `POST /activity`, `POST /channel/ops/{id}/ack` and `/done` | sync |
| Query | `/state/*` (nine routes), `GET /channel/ops` and its stream, `GET /channel/channels`, vocabulary, `GET /channel/state/...`, `GET /signal/sources`, `GET /signal/state/...`, `GET /activity` and its stream, `GET /status`, `GET /pipelines/{name}/resolved`, `POST /coordinate/read`, `/agents`, `/tree`, `/open-roots`, `GET /healthz` | the query processor |

- **`GET /work` is a command.** It sets the inflight run, whatever its HTTP verb.
- **`GET /channel/ops` is a query.** It reads without changing.

The exact table is `docs/contracts/actions.md`, beside the other contract pages and linked from `docs/contracts.md`, which keeps owning the manager's HTTP endpoints. Task 1.1 wrote it from the tree as it is, before any behaviour change. The draft above is kept for the record.

### D8. The client side of a component

**Decided with the user (task 1.4): the library INCLUDES the sender.** A typed
client of the same commands and queries replaces each hand-written
`manager.go`. The command and query types live once, and a change to a route
changes one type.

The client is a typed facade over the manager's EXISTING routes. The wire
shapes stay (non-goal).

Each client method builds the route's own path and body from the shared
types, and reads the route's own response. No uniform envelope — that
mapping is a later change.

**The components and their actions (task 1.3).** Every Go component except
the manager, its own actions, and what it sends to the manager:

| Component | Own actions (trigger → kind) | Sends to the manager |
|---|---|---|
| signals/cron | 15s tick → `FireJob` command. Source refresh → query | `GET /signal/sources`, `GET/PUT /signal/state`, `POST /signal/inbound`, `POST /signal/sources/{name}/status` |
| signals/alertmanager | webhook → `IngestAlerts` command. 15s registry loop → query | `GET /signal/sources`, `POST /signal/inbound`, status |
| signals/k8s-events | Events watch → `EmitEvents` command. 30s refresh → query | `GET /signal/sources`, `GET/PUT /signal/state`, `POST /signal/inbound`, status |
| signals/ha | 15s log poll + 1m states read → queries. Matched record → `EmitRecord` command | `GET /signal/sources`, `GET/PUT /signal/state`, `POST /signal/inbound`, status |
| signals/pulse | signed webhook → `IngestPulse` command. 15s registry loop → query | `GET /signal/sources`, `POST /signal/inbound`, status |
| signals/telegram | gateway-pushed update → `IngestUpdate` command. 15s registry loop → query | `GET /signal/sources`, `GET /signal/threads`, `POST /signal/inbound`, status |
| channels/telegram | ops long-poll → query. ack/done → commands. Bot API call via the gateway → command. offset persist → command | `GET /channel/ops`, `POST .../ack`, `POST .../done`, `GET /channel/channels`, `GET/PUT /channel/state`, status, `GET /channel/vocabulary` |
| gateways/telegram | getUpdates poll → query. Forward update / relay Bot API call → commands | nothing — never contacts the manager |
| platform/console | CR watch, ops stream, activity stream, UI routes → queries. ack, read, originate → commands | `GET /channel/ops/stream`, ack, `GET /channel/channels`, status, vocabulary, `GET /activity/stream`, `GET /status`, `GET /pipelines/{name}/resolved`, `GET /state/*`, `POST /command/conversations/*`, `POST /signal/inbound` |
| platform/context-sync | checkpoint ticker + work boundary → commands. Restore → command | nothing — reports to the runtime pod's own report URL |
| platform/egress-proxy | install-redirect, proxy connections → commands | nothing |
| platform/housekeeping | CronJob run → `Reclaim` command | `GET /state/conversations` |
| platform/mcp-aops | MCP tool call → forwards the caller's command/query | `/coordinate/*`, caller's token forwarded |
| platform/mcp-pulse | MCP tool call → forwards to Pulse | nothing — never contacts the manager |
| platform/workspace-sync | init container → `CloneRepos` command | nothing |
| runtimes/ollama | work long-poll → query (the claim is the manager's command). Run loop → command. Report → command | `GET /work`, `POST /work/done` |

Fifteen of the sixteen are stdlib-only. Only `runtimes/ollama` carries
third-party dependencies. Eight hand-write a `manager.go` with the same `do`
helper: the six signal adapters, `channels/telegram`, `platform/console`.

A component's own actions follow D6 whether or not it serves a route. The
cron adapter's tick is a trigger for a `FireJob` command, and its handler
sends `POST /signal/inbound` to the manager.

### D9. Migration

| Order | Step | Proof |
|---|---|---|
| 1 | Create the library and move the Bus into it, unchanged | The conformance suite and every test pass before and after |
| 2 | Point the manager at the library | The manager's tests pass |
| 3 | Add the sync mode and the registry | New tests |
| 4 | Add the query processor | New tests |
| 5 | Move the manager's routes, one family at a time | Each family keeps a test of its current response |
| 6 | Move the sweeps and timers, then the reconcilers, one kind at a time | Each reconciler's envtest passes unchanged |
| 7 | The other components, one at a time | Each component's own tests |

### D10. The library is the application layer, and it defines the message contracts

| Layer | Holds | Where |
|---|---|---|
| Triggers | HTTP routes, reconcile loops, sweeps, timers, queue messages | outside the library |
| Application | the processors and the message contracts | the library |
| Handlers | the domain logic of a command or a query | inside each component |

A trigger builds a message and reads a response. A handler receives a typed request and returns a typed result. Neither knows the other.

The library defines four base contracts, reusing what the Bus already has.

| Contract | Carries |
|---|---|
| **Command** | its kind, a command id the caller can repeat, an ordering key, a correlation id and a typed payload |
| **Query** | its kind, typed parameters and a page request: limit and offset |
| **Command response** | an outcome, `succeeded` for a sync command or `accepted` for an async one. A sync command carries its typed result. An async command carries the task id to read back. A refusal carries an error and no result |
| **Query response** | the typed data and a page: limit, offset and total. A refusal carries an error and no data |
| **Error** | a code from the closed set the Bus already has, and a detail |

`Queue`, `Kind`, `Key`, `CommandID` and `ErrorCode` move into the core as they are. `Queue` moves because the async modes name the queue a command is delivered on. The payload becomes typed for a handler, and stays bytes on the transport.

The existing routes map onto these. Where a route's response already fits, nothing changes. Where it does not, the action table says so.

These are Go types, independent of any port. Mapping them to a port, such as one uniform HTTP envelope, is a later change and not part of this one. The existing routes keep their wire shapes.

### D11. Middleware (decided with the user, task 1.4)

**Both processors take an ordered middleware chain.** Recovery, timeout and
logging wrap every handler, sync and async alike.

- A middleware is `func(next HandlerFunc) HandlerFunc`, where `HandlerFunc`
  is `func(ctx context.Context, req any) (any, error)` — the erased handler
  shape the registry stores.
- The chain is declared once, at processor construction, and applies in
  order. The library ships `Recover()`, `Timeout(d)` and a `slog`-based
  logger. All stdlib.
- For an async command the chain wraps the handler at CONSUMER dispatch
  time, beside the consumer pool's own handler timeout — the pool's bound
  stays, the middleware is the component's own policy on top.
- A sync command runs the same chain in the calling process.

### D12. Package names and the call shape (task 1.5)

**The core module is `lib/commandbus`, package `commandbus`.** The backend
module is `lib/commandbus/nats`, package `nats`, nested inside the core's
directory. Keeping the package name makes the Bus move imports-only (D3):
every `commandbus.X` identifier in the manager survives unchanged.

Go has no generic methods, so the typed calls are TOP-LEVEL GENERIC
FUNCTIONS over a processor value:

```go
// Registration — one handler and one mode per command kind.
func Register[C Command, R any](p *Processor, kind Kind, mode Mode, h func(context.Context, C) (R, error)) error
func RegisterQuery[Q Query, D any](p *QueryProcessor, kind Kind, h func(context.Context, Q) (D, error)) error

// The calls. The mode comes from the registration, never the caller.
func Send[C Command, R any](p *Processor, ctx context.Context, cmd C) (CommandResponse[R], error)
func Execute[Q Query, D any](p *QueryProcessor, ctx context.Context, q Q) (QueryResponse[D], error)
```

| Type | Is |
|---|---|
| `Processor` | the command processor: the registry, the routing, the Bus for the async modes |
| `QueryProcessor` | the query processor: its own registry, no Bus, no command processor reachable from a handler |
| `Mode` | `Sync`, `Regular`, `Convoy`, `HandOver` |
| `Command` | interface: `Meta() Meta`, where `Meta` carries `Kind`, `CommandID`, `Key`, `CorrelationID` |
| `Query` | interface: `QueryKind() Kind`, `Page() PageRequest` |
| `CommandResponse[R]` | outcome `succeeded`/`accepted`, result `R` or task id, error — never result and error together |
| `QueryResponse[D]` | data `D`, page (limit, offset, total), error — never data and error together |

The registry stores each handler erased to `HandlerFunc`. `Register` builds
the typed wrapper once. `Send[C, R]` looks the kind up. A type mismatch
between the registered handler and the call is refused, never panics.

An async `Send` marshals the command to JSON onto the bus. The consumer
side unmarshals back into `C` and runs the same registered handler through
the same middleware chain.

A query handler's signature receives only `ctx` and the query — no
processor value — so it cannot send a command (D5, compile-time).

### D13. Leader-gating finding (task 1.1)

controller-runtime gates a bare `manager.RunnableFunc` on leader election
by default: it implements no `NeedLeaderElection`. The `OpQueue.Run`, `conv`
and `in.signal` consumer-pool registrations in `cmd/manager/main.go` are
bare `RunnableFunc`s, so they run on the leader ONLY, whatever their
comments intend. `commandBusSweep` and the HTTP server declare
`NeedLeaderElection() false` explicitly and run on every replica.

The action table records the behaviour as it is. When section 5 converts
these triggers, each registration declares its posture explicitly.

Making the consumer pools run on every replica, as their comments intend,
is a behaviour change this change may carry deliberately. The system
tier's multi-replica lanes judge it.

## Risks / Trade-offs

- **[A shared module is the first in the repo]** → D2 and a spike before any move.
- **[Every library change needs a tag and a bump in the consumers]** → the library changes rarely, and a `go.work` file covers local work.
- **[Moving the Bus breaks the manager's imports]** → step 1 changes no behaviour, and the full suite runs before and after.
- **[A route's response changes by accident]** → the first task records every response, and each family keeps a test of it.
- **[The reconcilers are a large surface]** → they move last, one kind at a time, and each keeps its envtest unchanged.

## Migration Plan

D9 is the ordered sequence, and the spike results land before its first step. A rollback works at any step, because no wire contract changes.

## Open Questions

- ~~Whether the library includes the client side (D8).~~ **Decided: yes, the sender is in the library (task 1.4).**
- ~~Whether the processors take middleware.~~ **Decided: yes, an ordered chain on both processors (D11, task 1.4).**
- Whether a command publishes an event. It is not in this change unless asked for.
- ~~The package names and the final call shape.~~ **Settled in D12 (task 1.5).**
- Whether the consumer pools move to every replica as their comments intend (D13). Decided when section 5 converts them, judged by the multi-replica system lanes.
