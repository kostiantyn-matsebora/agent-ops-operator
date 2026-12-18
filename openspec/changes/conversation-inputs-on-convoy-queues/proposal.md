## Why

A conversation runs one input at a time, in order, while other conversations run in parallel. That is a **sequential convoy**. The command bus now has one for exactly this (`convoy-queues`, PR #532). Conversation inputs still use a hand-built copy of the same idea.

Today the copy works like this:

1. An input is appended to `Conversation.Inputs` on the conversation record.
2. The runtime pod long-polls `GET /work`. The manager re-reads the record every 2 seconds.
3. `dispatch.Next` returns nothing while `Inflight` is set. Otherwise it takes the pending inputs and sets `Inflight` with a compare-and-swap.
4. `POST /work/done` records the run, appends the input ids to `ProcessedInputIDs`, clears `Inflight` and moves the phase.
5. An unavailable context holds an input by leaving it pending.

Every part of that is delivery protocol, written by hand and kept on the record. The record is rewritten for each input, each dispatch and each report.

A convoy queue per conversation already gives one message in flight, order, redelivery and a delay. The server enforces it, with no lease and no compare-and-swap on a record.

## What Changes

- **Inputs use the bus's convoy queue.** One in flight, order, dedup by command id and delayed redelivery are the Bus's, and #532 already builds them. This change adds only what is specific to conversations:
  - a declared input family, durable and never dropped
  - a held input kept by renewal, so a holder that vanishes returns it within one bus-wide lease, with a numbered attempt ceiling
  - a purge when a conversation is deleted
  - two additions to the bus: `Purge(queue, key)` on `Bus` itself, and `ClaimKey`, a new optional interface beside it that claims one key's next message. A conversation is one key of the input queue, so deleting it purges that key and never the whole queue (design D3, D5)
  - the manager and record side: claim from the queue in `/work`, settle in `/work/done`, and the migration
- **`GET /work` claims from the conversation's convoy queue.** It no longer re-reads the record every 2 seconds. `POST /work/done` settles the claim.
- **The queue protocol moves out of every runtime.** A new `input-consumer` container, the same for every runtime, claims from `/work`, renews while a run goes on, enforces the run timeout, reports, and decides the pod's idle exit. The runtime container becomes a shared `runtime-host` plus a vendor harness and serves one run API. A runtime author writes only a harness.
- **The pod's runtime container is renamed `harness`**, from the retired name `worker`.
- **The manager gains `/work/renew` and `/work/failed`.** `GET /work` requires a `consumer` and returns the lease length.
- **The hand-built protocol is retired.** `Conversation.Inputs` and `ProcessedInputIDs` leave the record. The compare-and-swap dispatch and the "nothing inflight" check go with them.
- **What the record keeps.** The run history, with the inputs recorded on each run, stays the permanent record. A small "current run" stays for what reads it today (see the design).
- **Phase and pending count come from the queue.** `Queued` and `Idle` are derived from it.
- **A held input becomes a delayed redelivery.** An unavailable context no longer leaves the input pending on the record.
- **Close and delete remove the conversation's convoy queue.** The cascade already enqueues in order.
- **The console reads queued inputs through `/state`**, from the queue.
- **One-time migration.** Inputs already stored on records move to their queues during the rollout.

The queue wiring above is an implementation change behind the `Bus` interface, plus the removal of the hand-built protocol. It widens `Bus` by `Purge` and adds the optional `ClaimKey` interface beside it, and adds no abstraction beyond those two. The pod side adds its own new capabilities, named below.

**BREAKING:**

- The conversation record no longer carries `Inputs` and `ProcessedInputIDs`. Anything that reads them directly breaks. The design lists the readers.
- The runtime contract's major version is raised. A runtime that polls `/work` is refused by name. A third-party runtime must serve the run API.
- The runtime container is named `harness`, retired from `worker`. `kubectl logs -c worker` breaks.
- `CONVO_ID` carries the conversation's `ID`, not its `Name`. A runtime or tool that parsed it as the display name breaks.

## Open questions

The design decides each of these, or names the task that verifies it (tasks 1.1 to 1.4). None is guessed here.

- **Durability.** An input is a person's message. It cannot be derived again. The bus keeps an unconsumed message for 7 days, and the `memory` backend keeps nothing across a restart. The record keeps an input until its run is recorded. The queue must give the same guarantee, or the change loses messages. This question comes first.
- **Batching.** Today same-type pending inputs go out as one unit. A convoy queue hands over one message at a time.
- **Pending count and peek.** The console and the phase need the number and the text of the waiting inputs.
- **Migration during a rolling update.** Old replicas still write inputs to the record while new ones read the queue.
- **Direct consumption by the pod.** Rejected (design D8). The `input-consumer` speaks HTTP to the manager and holds no bus credential.
- **Redelivery against the input-consumer's retry.** A redelivered input and a retried report must not run or record twice.
- **Large payloads.** An input's body can be a blob (`PayloadRef`).

## Capabilities

### New Capabilities

- `input-consumer`: the container that claims, renews, times out, reports and decides the idle exit, and the manager endpoints it uses.
- `runtime-host`: the run API served by a shared in-repository library, one implementation per language and never published, the harness interface, and the `harness` container name.

### Modified Capabilities

- `command-bus`: the conversation input family is durable and never dropped silently, a held input is kept by renewal and a vanished holder returns it, an abandoned pull holds nothing, and deleting a conversation purges its queue.
- `runtime-contract`: the runtime serves a run API instead of polling, and the major version is raised. A harness or `input-consumer` container stuck in `CrashLoopBackOff` is reaped, since `restartPolicy: OnFailure` no longer lets the pod phase alone say it is dead.
- `state-store`: the conversation record holds no queue of inputs, and a settled input releases its payload.

`conversation-capacity` and `console-application` do not change. "Nothing inflight and nothing queued" and the work queue view keep their behaviour. Only how they are derived changes, which is design and not spec.

## Impact

| Area | Change |
|---|---|
| `platform/manager/internal/httpapi/server.go` | `tryDispatch` and `handleWorkDone` claim and settle through the bus. `/work/renew` and `/work/failed` are added, and `/work` takes a `consumer` |
| `platform/manager/internal/commandbus/` | `ClaimKey` fails back a claim landing on an abandoned pull. `Policy.AckWait` is removed. `in.conversation` declares the same attempt ceiling and backoff as the other input queues |
| `platform/input-consumer/` | a new component and image |
| the `runtime-host` library, in Node and Go | a local library, never published. The Node copy reaches its runtimes through a named build context. The Go copy is a local module reached by `replace` in each consumer's `go.mod`, and by that same named context only for the Docker image build. `.github/components.sh` and the CI build recipe pass the context |
| `runtimes/*` | each runtime drops its poll loop and becomes a harness behind `runtime-host` |
| `platform/manager/internal/runtimepod/`, `chart/` | the pod builder adds `input-consumer`, renames `worker` to `harness`, and the chart wires the images |
| `.github/retired-vocabulary.json` | the existing `worker` entry's message names the harness rename, in this same change |
| `platform/manager/test/stubruntime`, `test/conformance` | the stub becomes a harness, and the runtime conformance suite targets the run API |
| `platform/manager/internal/dispatch/` | `Next` stops reading `Inputs` and `Inflight` |
| `platform/manager/internal/state/`, `state/kube/`, `state/nats/` | `ConversationRecord` loses `Inputs` and `ProcessedInputIDs`. The `kube` mapping carries 19 uses of them |
| `platform/manager/internal/signalroute/`, `internal/chat/` | each of the three places that append an input today submits to the queue instead. A person's message is a chat signal, so `signalroute/conversation.go` is the main one. `chat/router.go` and `chat/coordinate.go` append today for commands, `invoke` and member results, and convert the same way. `chat/router.go` also reads the list, as do `chat/fanout.go` and `httpapi/server.go` |
| `platform/manager/internal/controller/` | the conversation reconciler derives phase and capacity from the queue |
| `platform/manager/internal/httpapi/state.go` | `/state/conversations` serves queued inputs from the queue |
| `platform/console/` | the work queue view |
| `docs/` reference | `concepts.md`, `contracts.md`, `contracts/runtime.md` (the serial rule and how `/work` claims), `configuration.md`, `console.md`, `crds/conversation.md` and `crds/conversation-input.md` (the deprecated fields, generated), `testing.md`, `CHANGELOG.md` |
| `.claude/rules/` | `invariants.md` (the strictly-serial row, the queue logs as a bounded state home, the conversation messages row), `terminology.md`, `wiring.md` |
| Adopter site | `introduction.md`, `getting-started.md`, `installation.md` and `docs/guides/*` do not mention the input queue. The documentation task checks each and records that. The `installation.md` upgrade note for the migration is the one addition |

**Builds on #532, which is merged.** The convoy queue code is in master.

- The `command-bus` spec on master still describes the log engine #532 replaced.
- No spec change for #532 exists yet, and it is owed separately.
- This change's deltas are additive and do not rely on those stale requirements.
