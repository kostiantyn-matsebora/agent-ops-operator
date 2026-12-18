## Context

See `proposal.md` for the why. This page holds the facts the decisions rest on.

| Fact | Where |
|---|---|
| A conversation's queued inputs are `ConversationRecord.Inputs`. A claim is `Inflight` plus a compare-and-swap on the record revision | `internal/state/record.go`, `internal/httpapi/server.go` `tryDispatch` |
| `GET /work` polls the record every 2 seconds, up to 30 seconds per call | `handleWork` |
| `dispatch.Next` returns nothing while `Inflight` is set. It batches consecutive same-type pending inputs into one unit | `internal/dispatch/dispatch.go` `batchSameType` |
| `POST /work/done` records the run, appends to `ProcessedInputIDs` (bounded to 50), clears `Inflight`, then moves the phase in a second write | `handleWorkDone` |
| An unavailable context holds the input by not consuming it | `handleWorkDone`, `tryDispatch` |
| `Claim(ctx, queue, consumerID)` takes the next task of a **queue**, not of a key | `internal/commandbus/commandbus.go` |
| Settle and fail need the task uid and the claim's token | same |
| Routing maps a queue name to regular, convoy or hand-over. The default is convoy | `internal/commandbus/nats/bus.go`, `wm_pubsub.go` |
| A claim reads one subscription per queue per process and returns any key's next message | `internal/commandbus/nats/lifecycle.go` `feedFor` |
| The record is shared by the `kube` and `nats` state backends. The `kube` mapping has 19 uses of the input fields | `internal/state/kube/mapping.go` |
| Human input is a chat signal since `channel-output-only` (#605). `signalroute/conversation.go` appends it, deduped on the payload blob key, while the input id is random. `chat/router.go` and `chat/coordinate.go` still append for commands, `invoke` and member results | `internal/signalroute/conversation.go`, `internal/chat/` |
| 13 non-test files read `Inputs`, `Inflight`, `ProcessedInputIDs` or `PendingInputs` | grep over `internal/` and `cmd/` |
| The same specs lean on an "inflight run" on the conversation | `aops-mcp-server`, `console-live-runs` |

## Goals / Non-Goals

**Goals:**

- One place owns "one input at a time, in order" for conversations: the convoy queue.
- No input is lost, by a restart, by the bus's retention or by a backend that forgets.
- A rolling update loses nothing and needs no downtime.
- A holder that vanishes never strands an input. A dropped connection, a restarted consumer and an abandoned claim all return the input to the queue within one bus-wide lease (D6).
- The queue protocol lives in one place, a container the same for every runtime (D12). A runtime author writes only a harness.

**Non-Goals:**

- `/work` and `/work/done` keep their meaning. Their caller changes: the `input-consumer` container calls them, and the runtime no longer polls. The runtime contract changes at its other edge, a run API (D12). That is one breaking release.
- No change to how channels, signals or the `conv` queue deliver.
- No new abstraction. The three additions, `ClaimKey` in D3, `Purge` in D5
  and `KeyLister` in D10, are called out and can be refused.

## Decisions

### D1. An input is never dropped by the bus

An input is a person's message. It cannot be derived again. Every other queue may lose a message, because the reconciler re-derives the work. This one may not.

The record keeps an input until its run is recorded. The queue must give the same guarantee.

A person's message now arrives as a chat signal, so "cannot be derived again" needs checking.

- The `in.signal` message is consumed when the signal is routed.
- Whether the stored `Signal` outlives it is **resolved** in Open Questions
  below: it does not, for a person's message. D1's premise holds in full.
- Inputs from commands, `invoke` and member results have no signal behind them.
- Option A is chosen whatever that check finds. It only decides how much of the premise holds for a person's message.

| Option | Verdict |
|---|---|
| **A. A durable input family.** No time to live and no expiry. A failure retries up to a ceiling, then dead-letters loudly (D6). Its own records bucket, because the shared one has a bucket-wide time to live. | **Chosen** |
| B. Keep inputs on the record and use the queue only as a doorbell | Rejected. It keeps the hand-built protocol |
| C. Write the record and the queue both | Rejected. Two sources of truth that drift |

What option A needs:

1. The input family declares no time to live. A task of this family leaves the queue only by settle, or when its conversation is deleted.
2. Its records live in a bucket with no age limit. **Done** (task 2.2):
   - `nats/bus.go`'s `Open` now also creates `cbtasks_durable`, with no `TTL`,
     for every queue `durableFamilyTokens` finds declared with unbounded
     attempts and no hand-over TTL — today just `in.conversation`.
   - `getDoc`/`putDoc`/`drop` route by `bucketFor`, and `taskMirror` watches
     both streams.
   - One residual, documented gap: `Feed` (`/state/tasks/stream`) still reads
     only the shared bucket's own stream, so this family's transitions do not
     appear on it. Merging two independently-sequenced streams needs its own
     composite resume token, left for a dedicated pass.
   - `/state/tasks/{id}`, `/state/tasks`'s counts and `/state/conversations`
     (what the console actually reads) are all unaffected, and
     `docs/contracts.md` states the gap.
3. A failure retries up to the family's attempt ceiling. The last failure dead-letters the input, and the conversation records a failed run and tells the person (D6). An input is never dropped silently.
4. The `memory` bus loses inputs on a restart. That is declared, not hidden. It stays for tests and a single replica.

### D2. One family, the conversation is the key

The family's name is `in.conversation`, `internal/commandbus/inventory.go`'s own declared queue. A message's key is the conversation name.

Routing in the bus is a function from the queue name to a mode, and the default is convoy. So the family needs no routing entry. One convoy queue per key, one message in flight, order and parallelism across keys are the bus's own (#532).

### D3. `/work` claims the conversation's own key

`Claim(queue, consumerID)` takes the next message of **any** key of a queue. `GET /work?convo=X` needs X's message, and a claim that returned another conversation's input would run it in the wrong pod.

| Option | Verdict |
|---|---|
| **A. A key-scoped claim, as an optional interface beside `Renewer`** | **Chosen** |
| B. One queue name per conversation, as `out.<channel>` does | Rejected. Each name adds a subscription and a registry watch in every process, and `feedFor` keeps them for the life of the process, so deleted conversations leak |
| C. Claim any key and route the message to its pod | Rejected. The pod pulls today, and a dispatcher would invert the model |

The optional interface is `ClaimKey(ctx, queue, key, consumerID)`. The convoy queue consumer controller already attaches to one key at a time, so a key-scoped claim attaches only that key's convoy queue. The `memory` backend implements it too, and the conformance suite covers it.

The long poll waits on that claim and not on a record re-read every 2 seconds. A new input reaches an idle pod as soon as it is published.

A pull whose caller is gone is abandoned. The bus can still answer it after the caller left, and the message it carries is then held for a holder that does not exist.

`ClaimKey` checks the caller's context after the claim and before it returns. If the caller left, it fails the claim back at once with no delay, so the message is Ready for the next claim.

The same rule applies when the record write that follows the claim loses its compare-and-swap. This was found live: an abandoned pull held an input for the whole ack wait.

### D4. The record keeps a small current run

`Inflight` stays, smaller. It holds the run id, the dispatch time, the task uid, the claim's token and the consumer, which is the pod's name. It drops `InputIDs`. The consumer is what lets a restarted `input-consumer` get its own held unit back (D12).

Two reasons:

1. `POST /work/done` arrives in a separate request, possibly on another replica. Settle needs the task uid and the claim's token. They have to live somewhere shared.
2. The `aops-mcp-server` and console specs record a move and show presence on "the inflight run".

`Inputs` and `ProcessedInputIDs` go. Settle by task uid and the command id dedup replace the processed ids.

### D5. Closing, deleting and pending counts need reads and one write on the bus

| Need | How |
|---|---|
| Is anything waiting, and how many | `Stats(queue)`. The phase is `Queued` when it is above 0 or a run is inflight, otherwise `Idle`. It also replaces `dispatch.PendingInputs`, whose callers in `httpapi/server.go` and `httpapi/status.go` read the same count |
| The text of what is waiting, for the console | `Peek(queue, limit)`, widened to any queue (resolved in Open Questions below) |
| A held input | `Fail` with a delay, so the redelivery waits for the context to come back |
| Delete a conversation | A new `Purge(queue, key)` on the bus. A conversation is one key, so this discards that conversation's waiting messages and removes its convoy queue. It never touches another key. There is no whole-queue purge |

`Purge` and `ClaimKey` are the two additions. `ClaimKey` is an optional interface. `Purge` is on `Bus` itself.

- The alternative is to drain every message with a settle. That records a success for each message that never ran.
- A closed conversation keeps its waiting inputs, as it keeps everything else today.
- Only delete removes them.

### D6. A held input is kept by renewal, and a vanished holder returns it

Exclusivity does not come from a lease. The server allows one message in flight per convoy queue, and every replica attaches to it.

The lease is the safety net for a holder that is gone.

It works as an unacknowledged message does in RabbitMQ: a consumer that keeps heartbeating holds the message, and one that stops loses it and the message is Ready again. The family declares **no lease of its own**.

It uses the bus-wide default, as every other queue does, and a live holder renews it.

The first version of this decision set the family's ack wait above the longest run, 70 minutes, and rejected heartbeats. That was wrong.

A holder that vanished stranded its input for 70 minutes: an abandoned pull, a dropped connection and a restarted consumer all did it. It was found on a live install, where a coordinator's parent never processed a member's result.

| Option | Verdict |
|---|---|
| Set the ack wait above the run limit (the first D6) | Rejected. A vanished holder strands the input for the whole wait |
| Each runtime heartbeats | Rejected. Five vendor implementations of the same protocol, and one for every runtime a third party builds |
| The manager renews while the pod is `Running` | Rejected. A running pod proves nothing about its run. A wedged runtime stays `Running` and is renewed forever |
| **A per-pod `input-consumer` claims, supervises and renews** | **Chosen**, with the pod layout of D12 |

How a held input behaves:

| Case | Result |
|---|---|
| The run is going | The `input-consumer` renews on every status poll, at a cadence derived from the lease the manager returns |
| The pod is gone | The conversation reconciler fails the claim at once, with no delay in the request. The lease is only the net |
| The pod sits `Running` but crash-loops | `restartPolicy: OnFailure` keeps the phase `Running` through the whole loop, so phase alone no longer says the pod is dead. Past `crashLoopRestarts` (3) restarts of the harness or `input-consumer` container in `CrashLoopBackOff`, the reconciler treats it the same as gone: delete the pod, fail the claim at once |
| The consumer restarted | It asks again with the same consumer identity and gets its own held unit back, so no second claim is made |
| The consumer's connection dropped, or nobody renews | The lease lapses and the input is Ready again |
| An abandoned pull | `ClaimKey` fails the claim back at once (D3) |

**Attempts.** A run that exceeds `RUN_TIMEOUT_MS` is cancelled and reported with `POST /work/failed` and the reason `timeout`. The input is delivered again after a delay. It does not loop forever.

- `in.conversation` declares the same attempt ceiling and backoff as the other input queues, `conv` and `in.signal`: 5 attempts, 1 to 30 seconds, jittered. It declares no number of its own. The delta spec's own SHALL states only the relative rule, so the three queues stay equal if the numbers ever move — these figures are today's values, recorded here for the console's "attempt N of 5" wording, not a bound the spec repeats.
- Each failed attempt is recorded on the conversation as a failed run, with its attempt number, so the console shows "timed out, attempt 2 of 5".
- A harness failure (`harness-exited`) counts against the same ceiling.
- After the last attempt the input dead-letters. The conversation records a final failed run and the person is told. The conversation stays open, so a reply can run again. The input is never dropped silently.
- `/work/failed` is also how infrastructure loss reports. `POST /work/done` is only for a run that finished, with a result or an error of its own.

`Policy.AckWait` has no user once the family stops overriding it, so the field is removed.

**The agreed sequence.** One consumer, one run at a time, and the lease is only the net for a holder that is gone.

```mermaid
sequenceDiagram
    autonumber
    participant Q as Bus (NATS, in.conversation)
    participant M as Manager
    participant C as input-consumer (same for every runtime)
    participant H as harness (runtime container)

    Note over C,M: pod start
    loop until a message arrives (long poll)
        C->>M: GET /work?convo&consumer
        M->>Q: ClaimKey(conversation key)
        Q-->>M: message (claimed, lease started)
        M-->>C: work unit + leaseMs
    end

    C->>H: POST /run (work unit, runId)
    H-->>C: 202 Accepted, Location: /run/{runId}, Retry-After

    loop until completed or timeout
        Note over C: wait Retry-After
        C->>H: GET /run/{runId}
        H-->>C: running (Retry-After)
        C->>M: POST /work/renew
        M->>Q: in-progress (keeps message reserved)
    end

    alt completed in time
        C->>H: GET /run/{runId}
        H-->>C: completed (report)
        C->>M: POST /work/done (report)
        M->>Q: settle (ack)
    else timeout (RUN_TIMEOUT_MS) or run failed
        C->>H: POST /run/{runId}/cancel
        H-->>C: cancelled
        C->>M: POST /work/failed (reason)
        M->>Q: fail with delay, message back to Ready
    end

    Note over C,M: consumer or manager dies mid-run
    Note over Q: renewals stop, lease lapses,<br/>message returns to Ready, no 70 min wait
    Note over C: idle exit is decided here only, with no claim open
```

### D7. Batching is dropped unless measured

Today consecutive pending inputs of one type go out as one unit. A convoy queue holds one message in flight, so it cannot hand over a batch without a second claim.

| Option | Verdict |
|---|---|
| **A. One input, one run** | **Chosen, unless the measurement says otherwise** |
| B. Claim the head, peek the followers, settle them together | Needs a second claim path and breaks one-in-flight |
| C. Merge a new input into a waiting message at submit | Messages are immutable once published |

The measurement:

- It is the share of runs that carry more than one input, read from `runs[].inputs` in the run history.
- The task list runs it before any code changes.
- If the share is high, this decision is reopened first.

**Not measurable from this session.** A remote implementing session has no
live install to read — no cluster, no state store, no `runs[].inputs`. Only
this repository's own clone.

- Option A stands UNMEASURED, not confirmed.
- A person with access to a live install's `/state/conversations` still owes
  this measurement before the decision counts as settled.
- The implementation proceeds on Option A anyway: the code cannot wait on a
  measurement nobody present can take, and one input one run is the simpler
  shape to build, and to revert from if the share turns out high.

### D8. Direct consumption of the bus by a pod is not done

A runtime pod could consume its queue from the bus itself. That needs a bus credential in the pod. The invariants say the manager reads no secrets and runtime pods talk only to the manager.

- `invariants.md`'s "Adapters get NO Kubernetes permissions from the operator" and the bus spec's "Nothing except the manager SHALL talk to the bus server" already forbid a pod holding a bus credential.
- Giving a pod `ClaimKey` access would mean minting and rotating a per-conversation bus credential inside the pod.
- The egress-proxy wall exists because a runtime is not trusted to hold credentials for anything it reaches.

**Rejected.** The manager alone claims from the bus. The `input-consumer` container speaks HTTP to the manager (D12), with no bus credential in the pod.

### D9. Redelivery and a retried report

A signal is delivered at least once, so the same signal can reach `signalroute` twice. Today `inputDelivered` and `queuedInput` catch that by the payload blob key. The input id is random, so it is not the command id.

- **The command id is the submit's idempotency key**, always one value the caller already derives the same way twice.
- A signal input uses the payload blob key, because the input id there is random and could not dedup. Commands, `invoke` and member results use the input id, which is deterministic for them.
- The bus's command id dedup then replaces `queuedInput`, and `inputDelivered` still checks the recorded runs.
- The budget reset a root input does (`Budget.ResetForInput`) stays a record write beside the submit.

Nothing else changes in kind:

- A retried report finds `Inflight` already cleared for that run id and is judged as today.
- A redelivered input after a pod crash runs again, as it does today when `Inflight` is cleared and the inputs re-dispatch.
- Delivery stays at least once, and the report stays idempotent per run id.

The `ProcessedInputIDs` list was bounded to 50 and could forget. The command id dedup window replaces it and is also bounded, and an input never expires, so a submit retried after the window could duplicate.

- The input family's dedup window SHALL outlast the longest retry of a submit, and the spec says so.
- The signal path keeps `inputDelivered`, which checks the recorded runs, as a second guard.
- A retry past the window and past that guard is a manager outage longer than the window, which is treated as out of scope.
- Whether the window is long enough for a retry after a manager restart is **to verify** in the system tests.

### D10. Large payloads

A message carries the input's `PayloadRef` and not the body. The blob is deleted after the settle, as it is today after pruning. `releaseInputBlobs` already deletes the blobs of a deleted conversation's queued inputs, reading the queue instead of the record.

It reads through `convinput.All`, not `Waiting`. `All` uses `commandbus.KeyLister` when the bus implements it, which both shipped backends do.

A blob stacked behind an unsettled head is then seen and released before `Purge` discards the whole key in the same pass. See Open Questions below for how this was found.

### D11. Migration: dual read for one release

This repository already has the pattern, for example the deprecated agent field in `dispatch.Next`.

| Release | Behaviour |
|---|---|
| N | Every writer submits to the queue. The reader also finds legacy inputs on a record. A leader sweep submits each one with its input id as the command id, which makes it idempotent, then clears it from the record. The record field and the CRD field stay, deprecated |
| N+1 | The fields are removed |

During N's rollout an old replica still appends to the record. The sweep runs on a timer, not once, so it catches those too.

### D12. The pod is an input-consumer and a harness, built on a shared runtime-host library

The queue protocol moves out of every runtime and into one container.

```
runtime pod
├─ input-consumer   one image for every runtime. Claims, renews, times out, reports
├─ harness          one vendor harness on the runtime-host library. Serves the run API
├─ context-sync     existing
└─ egress-proxy     existing
```

| Option | Verdict |
|---|---|
| Each vendor implements the run API itself | Rejected. Five implementations of idempotency, reattach, `409` and retained state |
| One container holding the consumer and the harness | Rejected. A restart of the consumer then kills the run, and it forces one language per build |
| A separate `runtime-host` process and image, with the harness as its child | Rejected. A second binary to build and publish, a stdio protocol, and child supervision, for a few hundred lines |
| **Shared `input-consumer`, plus a runtime container whose harness links a shared `runtime-host` library** | **Chosen** |

**`platform/input-consumer`** (image `agentops-input-consumer`) is the queue consumer for the pod's one conversation. It long-polls `GET /work`, starts the run, supervises it, and reports:

| Step | Call |
|---|---|
| Claim | `GET /work` on the manager, with its consumer identity |
| Start | `POST /run` on the runtime container, idempotent on the run id |
| Supervise | wait `Retry-After`, `GET /run/{runId}`, then `POST /work/renew` |
| Finished | `POST /work/done` |
| `RUN_TIMEOUT_MS` passed, or the run failed | `POST /run/{runId}/cancel`, then `POST /work/failed` |

It owns heartbeat, the run timeout, cancel, and the pod's idle exit. It exits only while it holds no claim, and it abandons its pending pull first. That closes the race where an input arrives as the pod goes idle.

To end the pod it calls `POST /shutdown` on the runtime container, whose process then exits 0. A pod ends only when every container exits.

**`runtime-host`** is a library inside this repository, never published as a package or an image. It implements the run API once per language, one for Node and one for Go, so each runtime links the same API:

| Call | Answer |
|---|---|
| `POST /run` | `202` with `Location` and `Retry-After`. The run id is the idempotency key. A different run id while one runs is `409` and names the running id |
| `GET /run/{runId}` | `running`, `completed` or `failed`, with the completion report once terminal. An unknown run id is `404` |
| `POST /run/{runId}/cancel` | The run ends as `failed` with the reason `cancelled`. Cancelling a finished run changes nothing |
| `GET /ready` | `200` once the harness reports its context usable |
| `POST /shutdown` | Stop the harness and exit 0 |

A runtime's image build copies the library from the repository through a named build context, so no registry is involved. Both implementations pass the same conformance suite.

It keeps the latest run's state, replaced by the next `POST /run`, since runs are serial. It trims the report to the published bounds once. It binds loopback only.

**A harness** is one per runtime (`pi`, `claude`, `claude-cli`, `ollama`, `copilot`). It executes one unit and can cancel it, behind a small in-process interface to the library: `execute(unit, signal)`, where the signal carries the cancel.

The library runs in the harness's own process and never restarts it between units, so `claude` and `pi` keep their vendor session open across units. A harness implements no heartbeat, timeout, polling or manager protocol.

Tool vocabulary, permission posture and how context is kept stay in the harness and stay out of the contract.

- **A cancel a harness ignores:** a process cannot end its own run by force, so the run API answers the cancel, gives the harness one shared settle window to return on its own, and exits the process if it has not. One number, shared by both languages, never invented per harness or per call. `OnFailure` restarts the container in place, on the same pod, and the input-consumer exits the same way — so nobody renews, and the lease lapses and returns the input to Ready (the row above, "The consumer's connection dropped, or nobody renews").
- **A harness that crashes mid-run:** the input-consumer detects it at once,
  the next time it reads the run, rather than waiting for the lease to lapse.
  It fails the claim with the reason `harness-exited`, then exits the same
  way so the kubelet restarts the harness container in place.

The manager gains endpoints for the `input-consumer`. `GET /work` requires a `consumer` and returns `leaseMs`. `POST /work/renew` takes the conversation, the run id and the consumer. `POST /work/failed` takes the same and a reason.

The lease token stays server-side, resolved from `Inflight`. A `/work` call without `consumer` is refused with `400` naming the contract version, so an old polling runtime fails loudly and never runs an input twice.

Third-party runtimes can implement the run API themselves. The library is not published, so a third party reads the contract and the conformance checklist.

### D13. The runtime container is named `harness`

The container that runs the vendor code is `worker` today, in the pod builder, the reconciler's start check and the console. "Worker" is a retired term, so it becomes `harness`. The `ROLE=worker` environment value goes with it. A person running `kubectl logs -c worker` breaks, and the changelog says so.

`.github/retired-vocabulary.json`'s existing `worker` entry already denies the word. Its `says` text is updated in this change to name the container rename, not a second entry for the same word.

## Risks / Trade-offs

- **[A message is lost]** → D1, and a system test that restarts the whole bus and the manager with inputs waiting.
- **[A vanished holder strands an input]** → D6, and real-NATS tests of an abandoned pull, a dropped connection and a restarted consumer.
- **[A lost heartbeat redelivers a live run]** → a renewing consumer holds its claim. A renew refused as lease-lost makes the `input-consumer` cancel its run first. A test holds a run longer than the bus-wide lease and finds one delivery.
- **[A run that always times out]** → five attempts, then a dead letter and a notice (D6).
- **[Version skew]** → one breaking release. An old runtime that still polls is refused by name (D12).
- **[A harness that ignores cancel]** → the process exits, the container restarts in place, and the lapsed lease releases the claim (D12).
- **[A crash-looping pod holds its slot forever]** → `restartPolicy: OnFailure` keeps it `Running` through the loop, so a fixed restart threshold (`crashLoopRestarts`, 3) reaps the pod once the kubelet itself gives up with `CrashLoopBackOff`. A single restart is the designed recovery and is never reaped.
- **[Loopback is reachable from a tool the agent runs]** → recorded in `docs/security.md`. The run API listens on loopback only.
- **[Two sources of truth during N]** → the sweep is idempotent by input id and runs on a timer. The system test rolls the manager under load.
- **[Dropping batching costs more runs]** → D7 measures first.
- **[The `kube` state backend has no bus]** → a `kube` installation now needs a durable bus. The `memory` bus stays valid only for tests and one replica, and the docs say so.
- **[`Purge` widens the `Bus` interface]** → it is the only change to `Bus` itself, and both backends implement it in the conformance suite.

## Migration Plan

1. Release N with the dual read and the sweep, behind no flag. A rollback to N-1 finds inputs on the queue that N-1 does not read. So the sweep also writes nothing back, and N-1 is not a supported rollback target after the first sweep. The release notes say so.
2. Wait one release. Confirm no record carries a legacy input.
3. Release N+1 removes the fields.

The runtime change of D12 ships in one breaking release, with the contract's major version raised. The chart pins every runtime image to the release, so the pods the new manager provisions already carry the `input-consumer`.

A pod already running the old image when the manager rolls over is refused at once. `/work` requires `consumer` unconditionally, with no grace window for a pod that predates the rollout, so it can never claim or renew again.

A run that pod already claimed before the rollover is not lost outright.
Its `/work/done` report carries no `consumer`, as the old image never did.
It still lands, through that endpoint's own unchanged, looser reading
(specs/input-consumer/spec.md).

The cost `[Version skew]` prices in is the pod's NEXT run — the one it can
no longer claim or renew.

The changelog carries the upgrade steps, including the container rename (D13).

## Open Questions

- ~~Whether `Peek` can serve the console's list for a convoy queue, or the
  console needs its own read.~~ **Resolved.** `nats/lifecycle.go`'s `Peek`
  refuses any queue that is not a hand-over queue, but the function it reads
  through, `records.go`'s `eligible`, has no hand-over-specific logic at all.
  `Peek` is widened to any queue. `Acknowledge` stays hand-over-only, since
  acknowledging is the hand-over claim mechanism itself.
- ~~Whether a chat signal's stored `Signal` outlives its `in.signal`
  message~~ **Resolved, by reading the two `in.signal` consumer branches
  (`internal/httpapi/ingesttask.go`, `replysignal.go`):**
  - The **unaddressed** branch (`publishOne`) always creates a durable
    `Signal` state-store record before the task can settle. A person's
    message never reaches this branch — it carries `conversationId` and
    takes the addressed branch instead.
  - The **addressed-reply** branch (`handleReplySignal`) creates a durable
    `Signal` record only on a DROP (`recordReplyDrop`). On success it calls
    `chat.Router.HandleAddressedReply` directly — no durable record is
    written before `appendInput` stores the input.
  - **D1's premise holds in full for a person's message.** The
    `in.conversation` message (or the record it migrates from, pre-cutover)
    is the only durable copy between the `in.signal` claim and `appendInput`'s
    own write. This is additional confirmation for Option A, not a reason to
    revisit it.
- ~~The exact family name.~~ **Resolved.** `in.conversation`, as declared in
  `internal/commandbus/inventory.go`.
- ~~`Peek` shows at most ONE waiting input per conversation, never the full
  list.~~ **Partially resolved.** `Bus.Peek`'s own contract offers a task
  only when "no earlier task of its key is unsettled," so a second input
  queued behind an unsettled first one is never offered — by the bus's own
  design (#532), not by anything this change built. `internal/convinput`'s
  `Waiting`/`Pending`/`PendingKeys` inherit the same ceiling and say so in
  their own doc comments. `Pending`'s boolean stays correct either way — the
  head alone answers "is anything waiting."
  - **The correctness-critical half is closed.** `releaseInputBlobs` could
    not see a blob stacked behind an unsettled head, yet `Purge` discarded
    it along with everything else in the same finalizer pass — a permanent
    leak, not a cosmetic gap (found reviewing task 3/4, fixed in task 6's
    commit). Closed by a new optional `commandbus.KeyLister` interface,
    following `KeyClaimer`'s own precedent, implemented by both shipped
    backends over the key-scoped walk each one's `Purge` already performed
    internally. `convinput.All` uses it when the bus offers it, falling
    back to `Waiting`'s head-only view otherwise.
  - **The read-only half stays open.** `GET /state/conversations`'
    `spec.inputs[]`, and any console queue view built on it, still
    under-counts a conversation with two or more inputs stacked behind an
    unsettled one — only the head renders. `KeyLister` could close this
    too, but no caller does yet. Left for a console follow-up.
- Task 2.2's own bucket split (above) opened one new, narrower gap: `Feed`
  (`/state/tasks/stream`) reads only the shared bucket's own JetStream
  stream, so `in.conversation`'s transitions never reach it.
  - **Not correctness-critical.** `/state/tasks/{id}` and `/state/tasks`'s
    counts read through the mirror, which watches both buckets, so neither
    is affected. The console never reads this route for a conversation's
    own inputs — it reads `/state/conversations` instead.
  - **Left open deliberately.** Merging two independently-sequenced streams
    into one gap-free, resumable feed needs a composite resume token, its
    own design decision, not one to fold into this change. `docs/contracts.md`
    states the gap, and `nats/queries.go`'s `Feed` carries the same note.
- **Renew cadence.** Resolved: `specs/input-consumer/spec.md`'s "A held input
  is renewed while its run goes on" requirement commits to exactly this
  cadence as a SHALL, not a recommendation.
- **Readiness.** Resolved: `specs/runtime-contract/spec.md`'s MODIFIED
  "context restoration" provision guarantees durable context is restored
  before `GET /ready` answers, and that the `input-consumer` makes no
  `GET /work` before then.
- **Ending the pod.** Resolved: `specs/input-consumer/spec.md`'s "The input-consumer decides the pod's idle exit" requirement has the `input-consumer` call `POST /shutdown` on the runtime container, then exit. The sidecars' behaviour on an exit `0` is the same path as before and is verified by the system lane of task 10.7.
- **Where the library lives.** It is a local package copied into each runtime image through a named build context. `components.sh` treats any directory with a `Dockerfile`, or a `go.mod` two levels down, as a component that ships an image. The library must sit where that discovery does not find it, and the runtimes' Dockerfiles and the CI build recipe must pass the context. Resolved in task 8.1: the library is `runtimes/host/node` and `runtimes/host/go`, neither a component, reached by a named build context and, for Go, a `replace` in the consumer's `go.mod`.
- **The spec that owns `/work`.** Resolved: `specs/input-consumer/spec.md`'s
  "The manager serves the input-consumer" requirement is where `/work`'s
  renew, failed and done endpoints' modified requirements now live.
- **Result size.** The report keeps the existing bounds, trimmed once by the host. The manager's request body limit stays, and its value is the existing one.
