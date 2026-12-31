---
title: Actions
permalink: /contracts/actions/
description: >-
  Every action the manager performs, classified as a command or a query,
  with its trigger, auth domain and response today. The table the
  command-query-processor-library conversion preserves.
---

# Actions

**An action is a command or a query, whatever triggers it.**

- **Command.** Changes state.
- **Query.** Returns state and changes nothing.
- **Trigger.** An HTTP route, a reconcile loop, a sweep, a timer, a queue
  message. It only builds the request and calls a processor. The work runs
  in a registered handler.

This page records the manager's surface **as it is today**, before the
command-query-processor-library conversion.

- **Kind column.** The classification each action carries. The conversion
  realizes a sync command with `Send` and an async command with `Post`.
- **Response column.** The wire contract today. The conversion must
  preserve it.
- **Table test.** Compares this table with the routes the manager serves
  and the reconcilers it registers. Fails on any action missing from it.

**A read with a side effect is a command.** `GET /work` claims an input and
sets the inflight run, so it is a command whatever its verb. `GET /channel/ops`
reads without changing, so it is a query.

## HTTP routes

Auth names the wrapper guarding the route. Every wrapper answers 401 on a
wrong token and 503 when its credential is unset, before the handler runs.
`coordinatorToken` is the one exception: its per-conversation token is checked
inside the handler.

| Auth | Credential |
|---|---|
| none | unauthenticated |
| adapterAuth | master adapter token or a derived per-adapter token |
| signalAuth | master adapter token or a derived signal-adapter token |
| stateAuth | master token, state-read token, or a stateAccess adapter token |
| commandAuth | the command token, alone |
| anyAdapterAuth | any adapter token |
| controlPlaneToken | the control-plane token, alone |
| coordinatorToken | per-conversation derived token, checked inside the handler |

The Reads / writes column names a query's read model or source of truth, and
a command's write target. A query with neither fails the table test.

The Module column names the module that owns the action. Every row names one
of the manager's modules or the foundation. An empty or unknown module fails
the table test.

| Method | Path | Kind | Auth | Response today | Reads / writes | Module |
|---|---|---|---|---|---| --- |
| GET | `/healthz` | query | none | 200 `{"ok":true}` | this pod's liveness | foundation |
| GET | `/work` | command · sync | none | 200 work unit · 204 wait timeout · 400 missing convo · 500 | claims an input, sets the inflight run | conversations |
| POST | `/work/done` | command · sync | none | 200 `{"ok":true}` · 400 · 404 · 409 · 500 | records the run, clears inflight, moves phase | conversations |
| POST | `/work/trace` | command · sync | none | 200 `{"ok":true}` · 400 · 404 | forwards accepted events to the in-process trace hub (runtime-trace design D3), stores nothing | conversations |
| POST | `/work/context` | command · sync | none | 204 · 400 plain text · 500 plain text | records context telemetry, patches status | conversations |
| GET | `/channel/ops` | query | adapterAuth | 200 one op · 204 wait timeout · 400 · 403 · 503 | bus hand-over queue `out.<channel>` (peek) | channels |
| GET | `/channel/ops/stream` | query | adapterAuth | 200 SSE op/vocabulary events · 400 · 403 · 404 · 500 | bus hand-over queue, receipt adapters only | channels |
| GET | `/channel/trace/stream` | query | adapterAuth | 200 SSE trace events · 400 · 403 | in-process trace hub, scoped to the adapter's own reach (design D5) | channels |
| POST | `/channel/ops/{id}/ack` | command · sync | adapterAuth | 200 `{"ok","deliveryTtlSeconds","consumed"}` · 400 · 403 · 404 · 409 · 503 | bus acknowledgement (hand-over or consume) | channels |
| POST | `/channel/ops/{id}/done` | command · sync | adapterAuth | 200 `{"ok":true}` · 400 | bus completion report | channels |
| POST | `/channel/inbound` | retired | adapterAuth | 410 `{"error","replacement"}` · 404 past grace · 401 | nothing — replacement `POST /signal/inbound` (kind chat) | channels |
| POST | `/channel/conversations/{name}/reopen` | retired | adapterAuth | 410 · 404 past grace · 401 | nothing — replacement `POST /command/conversations/{name}/reopen` | channels |
| POST | `/channel/conversations/{name}/delete` | retired | adapterAuth | 410 · 404 past grace · 401 | nothing — replacement `POST /command/conversations/{name}/delete` | channels |
| POST | `/channel/conversations/{name}/reset-context` | retired | adapterAuth | 410 · 404 past grace · 401 | nothing — replacement `POST /command/conversations/{name}/reset-context` | channels |
| GET | `/channel/channels` | query | adapterAuth | 200 `[{name,config,credentialEnvPrefix}]` · 400 · 403 · 500 | Channel CRs naming the adapter (informer cache) | channels |
| GET | `/channel/vocabulary` | query | adapterAuth | 200 vocabulary + revision header · 503 | chat Router vocabulary | channels |
| GET | `/channel/state/{channel}/{key}` | query | adapterAuth | 200 `{"value"}` · 403 · 404 · 500 | state store AdapterState | channels |
| PUT | `/channel/state/{channel}/{key}` | command · sync | adapterAuth | 200 `{"ok":true}` · 400 · 403 · 404 · 500 | state store AdapterState | channels |
| POST | `/channel/channels/{name}/status` | command · sync | adapterAuth | 200 `{"ok":true}` · 400 · 403 · 404 · 500 | Channel status condition | channels |
| POST | `/channel/read` | retired | adapterAuth | 410 · 404 past grace · 401 | nothing — replacement `POST /command/conversations/read` | channels |
| POST | `/command/conversations/{name}/close` | command · async | commandAuth | 202 `{"ok","invocationId","taskIds"}` · 400 · 404 · 409 · 500 | enqueues `conv` tasks (close cascade) | conversations |
| POST | `/command/conversations/{name}/reopen` | command · async | commandAuth | 202 `{"ok","invocationId","taskIds"}` · 400 · 404 · 409 · 500 | enqueues a `conv` task | conversations |
| POST | `/command/conversations/{name}/delete` | command · async | commandAuth | 202 `{"ok","invocationId","taskIds"}` · 400 · 404 · 409 · 500 | enqueues `conv` tasks (delete cascade) | conversations |
| POST | `/command/conversations/{name}/reset-context` | command · async | commandAuth | 202 `{"ok","invocationId","taskIds"}` · 400 · 404 · 409 · 500 | enqueues a `conv` task | conversations |
| POST | `/command/conversations/read` | command · sync | commandAuth | 200 `{"results","marked","skipped","failed"}` · 400 · 500 | thread read watermarks (monotonic, clamped) | conversations |
| POST | `/signal/inbound` | command · async | signalAuth | 202 `{"invocationId","taskIds","queued","reason"?}` · 400 · 404 · 500 | enqueues one `in.signal` task per admitted signal | signals |
| GET | `/signal/sources` | query | signalAuth | 200 `[{name,config,credentialEnvPrefix}]` · 400 · 403 · 500 | SignalSource CRs naming the adapter (informer cache) | signals |
| GET | `/signal/state/{source}/{key}` | query | signalAuth | 200 `{"value"}` · 403 · 404 · 500 | state store AdapterState | signals |
| PUT | `/signal/state/{source}/{key}` | command · sync | signalAuth | 200 `{"ok":true}` · 400 · 403 · 404 · 500 | state store AdapterState | signals |
| POST | `/signal/sources/{name}/status` | command · sync | signalAuth | 200 `{"ok":true}` · 400 · 403 · 404 · 500 | SignalSource status condition | signals |
| GET | `/signal/threads` | query | signalAuth | 200 `{"conversationId","correlationId"}` · 400 · 404 · 409 · 500 | conversation record by channel thread | signals |
| GET | `/state/conversations` | query | stateAuth | 200 `{"revision","items"}` · 400 · 500 | state store Conversations | conversations |
| GET | `/state/conversations/stream` | query | stateAuth | 200 SSE put/delete/bookmark/resync · 400 · 500 | state store Conversations watch | conversations |
| GET | `/state/conversations/{name}` | query | stateAuth | 200 conversation record · 400 · 404 · 500 | state store Conversations + Runs | conversations |
| GET | `/state/signals` | query | stateAuth | 200 `{"revision","items"}` · 400 · 500 | state store Signals | signals |
| GET | `/state/signals/stream` | query | stateAuth | 200 SSE put/delete/bookmark/resync · 400 · 500 | state store Signals watch | signals |
| GET | `/state/icons` | query | stateAuth | 200 raw icon bytes · 400 · 404 · 500 | state store Icons | foundation |
| GET | `/state/tasks` | query | stateAuth | 200 `{"stats"}` · 400 · 500 · 503 | command bus queue stats | foundation |
| GET | `/state/tasks/stream` | query | stateAuth | 200 SSE task events · 400 · 500 · 503 | command bus task feed | foundation |
| GET | `/state/tasks/{id}` | query | stateAuth | 200 task record · 400 · 404 · 500 · 503 | command bus task records | foundation |
| GET | `/state/dead-letters` | query | stateAuth | 200 `{"items"}` · 400 · 500 · 503 | command bus dead letters | foundation |
| GET | `/activity` | query | anyAdapterAuth | 200 `{"events","cursor","resync"}` · 503 | in-process activity ring buffer | foundation |
| GET | `/activity/stream` | query | anyAdapterAuth | 200 SSE activity/resync events · 500 · 503 | in-process activity ring buffer | foundation |
| POST | `/activity` | command · sync | anyAdapterAuth | 202 `{"ok":true}` · 400 · 403 · 503 | in-process activity ring buffer | foundation |
| GET | `/status` | query | anyAdapterAuth | 200 version/leader/slots/queues/cooldowns/storageOutage · 500 | pod lists, bus stats, cooldown book, breaker | foundation |
| GET | `/pipelines/{name}/resolved` | query | anyAdapterAuth | 200 resolved wiring · 404 | Pipeline + capability resolution (informer cache) | wiring |
| POST | `/coordinate/invoke` | command · sync | coordinatorToken | 200 `{"member","status"}` · 400 · 401 · 403 · 409 · 500 | creates or attaches a member conversation | coordination |
| POST | `/coordinate/close` | command · async | coordinatorToken | 200 `{"ok","invocationId","taskIds"}` · 400 · 401 · 403 · 500 | enqueues `conv` close tasks for descendants | coordination |
| POST | `/coordinate/escalate` | command · async | coordinatorToken | 200 `{"ok","invocationId","taskIds"}` · 400 · 401 · 403 · 500 | enqueues a `conv` escalate task | coordination |
| POST | `/coordinate/read` | query | coordinatorToken | 200 conversation projection(s) · 400 · 401 · 403 · 404 · 500 | state store Conversations (subtree-bound) | coordination |
| POST | `/coordinate/agents` | query | coordinatorToken | 200 `{"agents"}` · 400 · 401 · 403 · 500 | Coordinator wiring (informer cache) | coordination |
| POST | `/coordinate/tree` | query | coordinatorToken | 200 nested tree projection · 400 · 401 · 403 · 404 · 500 | state store Conversations (subtree) | coordination |
| POST | `/coordinate/open-roots` | query | coordinatorToken | 200 `{"roots"}` · 400 · 401 · 403 · 500 | state store Conversations (open roots) | coordination |
| PUT | `/control-plane/probes/{name}` | command · sync | controlPlaneToken | 200 `{"ok":true}` · 400 · 500 · 503 | probe ConfigMap in the control namespace | foundation |
| GET | `/control-plane/probes/{name}` | query | controlPlaneToken | 200 `{"name","key","value"}` · 400 · 404 · 500 · 503 | probe ConfigMap in the control namespace | foundation |
| ANY | `/control-plane/` | query | controlPlaneToken | 404 `{"error"}` | the request path — no kind matches, catch-all 404 | foundation |

**Leader proxy.** On a non-leader replica every route above is reverse-proxied
to the leader except `/healthz`, `/state/*`, `/channel/ops`,
`/channel/ops/stream`, `/channel/ops/{id}/ack` and `/channel/ops/{id}/done`. A
failed proxy attempt falls through to the local handler. The exemption is a
property of the route, never of its kind.

**Retired routes.** The five retired routes are not actions — they perform
nothing. They answer 410 naming their replacement for one manager release
after channel-output-only, then 404 once `CHANNEL_V3_GRACE_OVER` is set. They
stay registered behind `adapterAuth`, so an unauthenticated caller still sees
401 first.

## Reconcilers

Every reconciler is a command trigger: a watch event builds a reconcile
command carrying the object key, and the reconcile logic runs in the
command's handler. All reconcilers run only on the leader-elected replica.

| Controller | CRD kind | Trigger | Leader-gated | Changes | Module |
|---|---|---|---|---| --- |
| channeladapter | ChannelAdapter | watch | yes | adapter Deployment, conditions | channels |
| channel | Channel | watch | yes | chat registry, adapter-state release, conditions | channels |
| signaladapter | SignalAdapter | watch | yes | adapter Deployment, conditions | signals |
| signalsource | SignalSource | watch | yes | cooldown/receipt/state release, conditions | signals |
| pipeline | Pipeline | watch | yes | validation, bound claims, Ready condition | wiring |
| agentcapability | AgentCapability | watch | yes | validation, conditions | wiring |
| coordinator | Coordinator | watch | yes | validation, workspace resolution, Ready condition | coordination |
| conversation | Conversation | state feed + pod watch | yes | admission, pods, ConfigMaps, phases, timers | conversations |
| signal | Signal | state feed | yes | routing, cooldowns, TTLs, notices | signals |
| iconsync-agentcapability | AgentCapability | watch | yes | IconFetched condition, icon bytes | foundation |
| iconsync-agentprofile | AgentProfile | watch | yes | IconFetched condition, icon bytes | foundation |
| iconsync-agentruntime | AgentRuntime | watch | yes | IconFetched condition, icon bytes | foundation |
| iconsync-mcpconfig | MCPConfig | watch | yes | IconFetched condition, icon bytes | foundation |
| iconsync-mcptoolset | MCPToolset | watch | yes | IconFetched condition, icon bytes | foundation |

The conversation reconciler also carries the **auto-close and auto-delete
timers**: an idle or closed conversation past its configured age enqueues a
`conv` task through the same path `/command/conversations/{name}/close` and
`/delete` use. The timers are triggers inside the reconcile pass, not separate
registrations.

## Sweeps, timers and other runnables

| Name | Trigger | Leader-gated | Changes | Module |
|---|---|---|---| --- |
| OrphanSweeper | ticker, 5 min, nats state backend only | yes | deletes runtime pods and MCP ConfigMaps whose record is gone | conversations |
| commandBusSweep (`nats.Bus.Run`) | ticker | no — explicit `NeedLeaderElection() false` | sweeps consumed tasks, lapsed leases, dead letters, idle convoy queues | foundation |
| OpQueue.Run | watch-fed mirror + wake channel | yes — bare `RunnableFunc` default | maintains the op mirror read model, runs in-process channel pools | channels |
| conv consumer pool | bus claim loop on `conv` | yes — bare `RunnableFunc` default | runs HandleConvTask (queue-message trigger) | conversations |
| in.signal consumer pool | bus claim loop on `in.signal` | yes — bare `RunnableFunc` default | runs HandleIngestSignalTask (queue-message trigger) | signals |
| kube state store Run | informer/watch loop, kube backend only | yes — bare `RunnableFunc` default | maintains the state store's cached view | foundation |
| nats state store Run | mirror loop, nats backend only | yes — bare `RunnableFunc` default | maintains the state store's mirrored view | foundation |
| nats state importer | one-shot on election | yes — waits on `Elected()` | imports Kubernetes state into the nats store once | foundation |

**Leader-gating note.** controller-runtime gates a bare `manager.RunnableFunc`
on leader election by default — it implements no `NeedLeaderElection`. The
registrations marked "bare `RunnableFunc` default" above run on the leader
only, whatever their wiring comments intend. `commandBusSweep` and the HTTP
server declare `NeedLeaderElection() false` explicitly and run on every
replica.

The health and readiness probes on the probe port (`:8081`, `healthz` and
`readyz` checks including `command-bus` and `state-store`) are queries about
this pod. They are controller-runtime's own surface, not routes of the API
mux.

## Queue messages

A queue message is a trigger too: the consumer pool claims a task and calls
the registered handler. The delivery mode is the queue's, declared once in
the bus inventory — the caller never chooses it.

| Queue | Delivery | Handler | Action | Module |
|---|---|---|---| --- |
| `conv` | regular | HandleConvTask | conversation verbs: close, exit, reopen, delete, reset-context, escalate, auto-close | conversations |
| `in.signal` | regular | HandleIngestSignalTask | stores one admitted signal, then routes it | signals |
| `out.<channel>` | hand-over | adapter over `/channel/ops`, or the in-process provider for a receipt adapter | one outbound message: stable, ephemeral, topic or delete-conversation | channels |
