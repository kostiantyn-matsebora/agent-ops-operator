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

**Non-Goals:**

- No change to the runtime contract. `/work` and `/work/done` keep their shape and their status codes.
- No change to how channels, signals or the `conv` queue deliver.
- No new abstraction. The two additions, `ClaimKey` in D3 and `Purge` in D5, are called out and can be refused.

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
| **A. A durable input family.** No time to live, no expiry, no dead-letter drop. Its own records bucket, because the shared one has a bucket-wide time to live. | **Chosen** |
| B. Keep inputs on the record and use the queue only as a doorbell | Rejected. It keeps the hand-built protocol |
| C. Write the record and the queue both | Rejected. Two sources of truth that drift |

What option A needs:

1. The input family declares no time to live. A task of this family leaves the queue only by settle, or when its conversation is deleted.
2. Its records live in a bucket with no age limit. **Done** (task 2.2): `nats/bus.go`'s `Open` now also creates `cbtasks_durable`, with no `TTL`, for every queue `durableFamilyTokens` finds declared with unbounded attempts and no hand-over TTL — today just `in.conversation`. `getDoc`/`putDoc`/`drop` route by `bucketFor`, and `taskMirror` watches both streams. One residual, documented gap: `Feed` (`/state/tasks/stream`) still reads only the shared bucket's own stream, so this family's transitions do not appear on it — merging two independently-sequenced streams needs its own composite resume token, left for a dedicated pass. `/state/tasks/{id}`, `/state/tasks`'s counts and `/state/conversations` (what the console actually reads) are all unaffected, and `docs/contracts.md` states the gap.
3. A failure parks and retries. It never ends in the dead-letter drop.
4. The `memory` bus loses inputs on a restart. That is declared, not hidden. It stays for tests and a single replica.

### D2. One family, the conversation is the key

The family's working name is `in.conversation`. It is not final until the inventory is changed, see Open Questions. A message's key is the conversation name.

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

### D4. The record keeps a small current run

`Inflight` stays, smaller. It holds the run id, the dispatch time, the task uid and the claim's token. It drops `InputIDs`.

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

### D6. The redelivery timer outlives a run

Exclusivity does not come from a lease. The server allows one message in flight per convoy queue, and every replica attaches to it. No replica holds the queue.

The broker still redelivers a message nobody acknowledges. That timer is the ack wait. It is not exclusivity. It is the safety net for a message whose holder is gone.

A run can last 3600 seconds, the runtime's `RUN_TIMEOUT_MS` default. If the timer is shorter, the broker delivers the input again while the run goes on.

| Option | Verdict |
|---|---|
| **A. Set the ack wait of the input family above the run limit, plus a margin** | **Chosen** |
| B. A replica sends in-progress signals while the run is inflight | Rejected. It needs a holder that survives, a heartbeat and renewal logic, which is the leasing we dropped |

A pod that dies mid-run does not wait for the timer. The conversation reconciler already clears `Inflight` when the pod is gone. It will now fail the task with a delay, so the input redelivers.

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

### D8. Direct consumption by the pod is not done

A runtime pod could consume its queue itself. That needs a bus credential in the pod. The invariants say the manager reads no secrets and runtime pods talk only to the manager. The `/work` contract is also the one every runtime already implements.

**Answered by architecture, not a live spike.** This is a settled invariant,
not an empirical unknown — no NATS server needed to confirm it:

- `invariants.md`'s "Adapters get NO Kubernetes permissions from the
  operator" and the bus spec's "Nothing except the manager SHALL talk to the
  bus server" both already forbid a runtime pod holding a bus credential.
- Giving a pod `ClaimKey` access would mean minting and rotating a
  per-conversation bus credential, scoped to one key, inside every runtime
  image (`claude`, `claude-cli`, `ollama`, `copilot`, `pi`) — five vendor
  surfaces instead of one `/work` contract.
- The egress-proxy wall (`platform/egress-proxy/`) exists specifically
  because a runtime is not trusted to hold its own credentials for anything
  it reaches.

**Rejected.** The pod keeps long-polling `/work`. The manager alone claims
from the bus.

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

## Risks / Trade-offs

- **[A message is lost]** → D1, and a system test that restarts the whole bus and the manager with inputs waiting.
- **[A redelivery timer shorter than a run]** → D6, and a test with a run longer than the ack wait of the other queues.
- **[Two sources of truth during N]** → the sweep is idempotent by input id and runs on a timer. The system test rolls the manager under load.
- **[Dropping batching costs more runs]** → D7 measures first.
- **[The `kube` state backend has no bus]** → a `kube` installation now needs a durable bus. The `memory` bus stays valid only for tests and one replica, and the docs say so.
- **[`Purge` widens the `Bus` interface]** → it is the only change to `Bus` itself, and both backends implement it in the conformance suite.

## Migration Plan

1. Release N with the dual read and the sweep, behind no flag. A rollback to N-1 finds inputs on the queue that N-1 does not read. So the sweep also writes nothing back, and N-1 is not a supported rollback target after the first sweep. The release notes say so.
2. Wait one release. Confirm no record carries a legacy input.
3. Release N+1 removes the fields.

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
- The exact family name. `in.conversation` is a working name until the inventory is changed.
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
