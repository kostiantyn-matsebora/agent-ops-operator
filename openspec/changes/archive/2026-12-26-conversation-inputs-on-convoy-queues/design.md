## Context

See `proposal.md` for the why. This page holds the facts the decisions rest on.

**Current structure (manager-modulith branch).** The paths below name the current locations.

| Was | Now |
|---|---|
| `internal/commandbus` (the `Bus` interface) | `lib/cqrs-command` (the `Transport` interface) |
| `internal/commandbus/nats` | `lib/cqrs-command-nats` (the JetStream backend, convoy queues #532) |
| `internal/state` and its `kube`/`nats` backends | `internal/foundation/state` and its backends |
| `chat/coordinate.go` member-result append | `internal/coordination/handler` (the `manager-modulith` change, tasks §8) |

Chat origination (`chat/router.go`, `signalroute/conversation.go`) is transitional until the conversations module (the `manager-modulith` change, tasks §10).

| Fact | Where |
|---|---|
| A conversation's queued inputs are `ConversationRecord.Inputs`. A claim is `Inflight` plus a compare-and-swap on the record revision | `internal/foundation/state/record.go`, `internal/httpapi/server.go` `tryDispatch` |
| `GET /work` polls the record every 2 seconds, up to 30 seconds per call | `handleWork` |
| `dispatch.Next` returns nothing while `Inflight` is set. It batches consecutive same-type pending inputs into one unit | `internal/dispatch/dispatch.go` `batchSameType` |
| `POST /work/done` records the run, appends to `ProcessedInputIDs` (bounded to 50), clears `Inflight`, then moves the phase in a second write | `handleWorkDone` |
| An unavailable context holds the input by not consuming it | `handleWorkDone`, `tryDispatch` |
| `Claim(ctx, queue, consumerID)` takes the next task of a **queue**, not of a key | `lib/cqrs-command/transport.go` (`Transport`) |
| Settle and fail need the task uid and the claim's token | same |
| Routing maps a queue name to regular, convoy or hand-over. The default is convoy | `lib/cqrs-command-nats/bus.go`, `wm_pubsub.go` |
| A claim reads one subscription per queue per process and returns any key's next message | `lib/cqrs-command-nats/lifecycle.go` `feedFor` |
| The record is shared by the `kube` and `nats` state backends. The `kube` mapping has 19 uses of the input fields | `internal/foundation/state/kube/mapping.go` |
| Human input is a chat signal since `channel-output-only` (#605). `signalroute/conversation.go` appends it, deduped on the payload blob key, while the input id is random. `chat/router.go` appends for commands and `invoke`. Member results append in `coordination/handler` | `internal/signalroute/conversation.go`, `internal/chat/router.go`, `internal/coordination/handler` |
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

- The `in.signal` message is settled once the ingest handler has stored the `Signal` record.
- **Spike 1.2 verdict.** The stored `Signal` outlives its `in.signal` message, but not its input. The record stays non-terminal while it is routed. `signalroute` then appends the input and the `Signal` goes terminal, which stamps `ExpiresAt` (`SignalRecord.Finish`, completion plus the phase's TTL) and removes it on expiry.
- From the moment the input is on the queue, the input is the only copy of the person's words. A run can keep it waiting far longer than a terminal `Signal` lives, so the `Signal` is no safety net, and option A below holds in full.
- Inputs from commands, `invoke` and member results have no signal behind them.
- Option A is chosen whatever that check finds.

| Option | Verdict |
|---|---|
| **A. A durable input family.** No time to live, no expiry, no dead-letter drop. Its own records bucket, because the shared one has a bucket-wide time to live. | **Chosen** |
| B. Keep inputs on the record and use the queue only as a doorbell | Rejected. It keeps the hand-built protocol |
| C. Write the record and the queue both | Rejected. Two sources of truth that drift |

What option A needs:

1. The input family declares no time to live. A task of this family leaves the queue only by settle, or when its conversation is deleted.
2. Its records live in a bucket with no age limit, because NATS 2.10 cannot expire per key (spike 1.2). The bucket is `cbinputs`, opened only when the inventory has a `NeverDrop` declaration.
   - Per-message TTL arrived in server 2.11. This repo runs `nats-server` 2.10.26 and `nats.go` 1.39.1, which has no such option.
   - A throwaway test put two keys in a one-second bucket and a no-limit bucket. After 2.5s the first read "key not found" and the second held both.
   - A record routes to `cbinputs` by the escaped queue name its key starts with. It reaches the same task mirror as the shared bucket, so `Stats`, `Running` and the dead-letter listing read both.
3. A failure parks and retries. It never ends in the dead-letter drop. The declaration is `Policy.NeverDrop`: every failure retries after its backoff whatever its code, a lapsed lease retries too, and the broker's `MaxDeliver` is unlimited.
4. The `memory` bus loses inputs on a restart. That is declared, not hidden (`memory.InputsSurviveRestart` is `false`, with a test). It stays for tests and a single replica, and is refused above one replica as before.

**Declared as built (task 2.1).** `in.conversation`: `TTL` zero, `NeverDrop`, `ParkCoolOff` zero, `AckWait` 65 minutes (`InputRunLimit` plus `InputAckMargin`), `DedupWindow` 24 hours (`InputDedupWindow`, see D9). It has no `Attempts`, because nothing bounds it.

- The `Feed` reads the shared bucket's stream, and a second bucket has a second sequence, so the input family's changes are **not on `Feed`**.
- Its state is read through `Stats`, `Running` and `GetTask`. A consumer of `Feed` that needs input events is its own task.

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

The optional interface is `command.KeyClaimer`, `ClaimKey(ctx, queue, key, consumerID)`. The convoy queue consumer controller already attaches to one key at a time, so a key-scoped claim attaches only that key's convoy queue. The `memory` backend implements it too, and the conformance suite covers it.

**Spike 1.2 verdict.** Yes — a pull consumer on one key's convoy subject, with one message in flight, is delivered only that key's messages: with `A`, `B`, `A` published, the consumer of `B` saw one message, `B`'s.

- On `nats`, `ClaimKey` ensures the key's registry entry, creates or finds its shared durable consumer (`convoyConsumerConfig`, the same config every attach asks for) and pulls with a bounded wait.
- It keeps no subscription between calls, so a deleted conversation leaves nothing in the process, and the sweep removes an idle key's consumer as it does any convoy queue's.
- It is refused with `ErrInvalidRequest` on a regular queue and an empty key. The hand-over queues claim by acknowledgement and have no `ClaimKey` on `nats`.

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
| The text of what is waiting, for the console | **Not `Peek`.** Spike 1.4: on `nats`, `Peek` refuses a queue that is not a hand-over queue (`ErrInvalidRequest`). Where it does answer (`memory`, hand-over queues) it lists only what a consumer may be handed next, which is each key's head, so a key's waiting messages behind its head are never listed. The console needs its own key-scoped read of a key's unsettled messages in order, over the task mirror. Task 3 built it as the optional `KeyWaiter.WaitingKey` (see `WaitingKey as built` below), so no separate task remains |
| A held input | `Fail` with a delay, so the redelivery waits for the context to come back |
| Delete a conversation | A new `Purge(queue, key)` on the bus. A conversation is one key, so this discards that conversation's waiting messages and removes its convoy queue. It never touches another key. There is no whole-queue purge |

**`WaitingKey` as built (task 3).** The key-scoped read is the optional interface `command.KeyWaiter`, `WaitingKey(ctx, queue, key, limit)`, beside `KeyClaimer` and not on `Transport`.

- It returns the key's unsettled messages oldest first, including the held one, and changes nothing.
- `memory` reads the entry log (`entrylog.UnsettledKey`). `nats` reads the task mirror, so a read is as fresh as the mirror, never a replica read.
- An empty key is refused. `command.Bind` forwards it, so a lane-bound view offers it exactly when the transport does.
- The conformance scenario `testWaitingKeyListsOneKey` runs on both backends. The manager's `inputqueue` package is the only caller.

`Purge`, `ClaimKey` and `WaitingKey` are the three additions. `ClaimKey` is the optional interface `command.KeyClaimer` and `WaitingKey` is `command.KeyWaiter`. `Purge` is on `command.Transport` itself, and both backends implement all three.

**`Purge` as built (task 2.3).** It removes the key's unsettled tasks and the key's convoy queue, and records no success.

- No `succeeded` entry and no dedup mark, so a command id it removed is free to be submitted again.
- A task held under a lease goes with the rest, and its holder's later `Settle` reads `ErrNotFound`.
- A settled task (a dead letter, a success inside its dedup window) is not waiting, so it stays.
- On `nats` the stream is purged by the key's own subject, so no other key can be touched, then the registry entry and the consumer go, then the records. A regular queue, whose messages share one subject, is refused with `ErrInvalidRequest`.

- The alternative is to drain every message with a settle. That records a success for each message that never ran.
- A closed conversation keeps its waiting inputs, as it keeps everything else today.
- Only delete removes them.

### D6. The redelivery timer outlives a run

Exclusivity does not come from a lease. The server allows one message in flight per convoy queue, and every replica attaches to it. No replica holds the queue.

The broker still redelivers a message nobody acknowledges. That timer is the ack wait. It is not exclusivity. It is the safety net for a message whose holder is gone.

A run can last 3600 seconds, the runtime's `RUN_TIMEOUT_MS` default. If the timer is shorter, the broker delivers the input again while the run goes on.

| Option | Verdict |
|---|---|
| **A. Set the ack wait of the input family above the run limit, plus a margin** | **Chosen.** `Policy.AckWait` is a per-queue value, 65 minutes for this family, and a queue that declares none keeps the bus-wide lease. It sets the consumer's ack wait, the lease a claim records and the lease a renewal extends |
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

**Measurement verdict (task 1.1).** The demo cluster (`k3d-agentops-demo`) runs
no manager and holds zero conversations, so the multi-input share is unmeasurable
here. Option A stands as the default. Reopen it if production run history shows a
high multi-input share.

### D8. Direct consumption by the pod is not done

A runtime pod could consume its queue itself. That needs a bus credential in the pod. The invariants say the manager reads no secrets and runtime pods talk only to the manager. The `/work` contract is also the one every runtime already implements.

**Spike 1.3 verdict: no.** The evidence:

- The bus credential is one username and password for the whole server, with no per-subject permission, and the `nats` chart delivers it as `NATS_USER`/`NATS_PASSWORD` to the manager's Deployment alone (`chart/templates/deployment.yaml`). A pod holding it could read and write every stream and bucket the install keeps, the state store included, not just its own queue.
- The NATS server's NetworkPolicy admits ingress from the manager pods and its own peers only. A runtime pod runs in the conversations namespace, and its own policy admits no ingress at all and reaches the manager alone.
- It would give the pod a Secret the manager does not read and the kubelet would have to resolve for an agent that runs untrusted tool calls, against the placement rule and `allowPodExecution` being the secrets boundary.
- The `/work` contract is what every runtime already implements, so a pod consuming its own queue would split the contract in two.

A key-scoped `ClaimKey` served through `GET /work` gives the pod the same wake-up with no credential in it.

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

- The input family's dedup window SHALL outlast the longest retry of a submit, and the spec says so. It is 24 hours (`InputDedupWindow`), and the sweep drops a succeeded record once it has passed.
- The signal path keeps `inputDelivered`, which checks the recorded runs, as a second guard.
- A retry past the window and past that guard is a manager outage longer than the window, which is treated as out of scope.
- Whether the window is long enough for a retry after a manager restart is **to verify** in the system tests.

### D10. Large payloads

A message carries the input's `PayloadRef` and not the body. The blob is deleted after the settle, as it is today after pruning. `releaseInputBlobs` already deletes the blobs of a deleted conversation's queued inputs. It reads the queue through `Peek` instead of the record.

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

- **Resolved (task 1.4).** `Peek` cannot serve the console's list for a convoy queue. The console needs its own read of a key's waiting messages, in order, with their text and count. It was built as `KeyWaiter.WaitingKey` (task 3), a key-scoped read over the task mirror on both backends with a conformance scenario, and it satisfies the console's need, so no separate task remains. `Stats` already gives the count.
- **Resolved (task 1.2).** A chat signal's stored `Signal` outlives its `in.signal` message but goes terminal when the input is queued and then expires. D1's premise holds in full.
- **Resolved (task 2.1).** The family name is `in.conversation` (`command.QueueConversationInput`).
- **Resolved (task 3).** Nothing that consumes `Feed` needs the input family's events. The reconciler's own feed (`controller/feed.go`) is the state store's conversation feed, and a `Submit` writes the record beside the bus submit (`LastActivity`), which is what wakes the reconciler. `/state/tasks/stream` is a generic task feed that passes any queue's events through. The out-queue mirror (`channels/handler/run.go`) filters by command id and its `out.` prefix, so an `in.conversation` event is ignored. The console reads queued inputs through `/state/conversations`, not the feed.
- The ack wait is a compiled constant, `InputRunLimit` plus `InputAckMargin` (`InputAckWait`). Whether it follows the runtime's `RUN_TIMEOUT_MS` from the environment is open, and matters only if an install raises that limit past 65 minutes.
