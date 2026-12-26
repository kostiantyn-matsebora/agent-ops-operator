# Cross-review — manager-modulith (task 11.4)

Reviewer: a role other than the backend-developer that wrote the sections.
Read-only. No code edited, nothing committed, `tasks.md` not ticked.

## Method

- Read the design (D1 to D11), the boundary spec, `layering.md` and `layering.json`.
- Ran `layering-check.py` and `size-check.py`. Both report clean.
- Wrote an independent import scan over every non-test file of the six modules. Cross-module imports outside `contract/`: none. `trigger/` imports of `handler`, `store` or `domain`: none. Domain imports of `k8s.io`, `net/http` or NATS: none.
- Ran `go build ./...`, `go vet ./...` and the unit tier of the module packages. All pass, except `internal/signals/store`, which needs `KUBEBUILDER_ASSETS` (unset here, not a defect).
- Compared moved code with the baseline (`423abfe5`) through rename detection, and read `assertion-changes.md` end to end.

## Verdicts

| Section | Commit | Verdict |
|---|---|---|
| §4 kernel, foundation, modtest | `668b04da` | Sound |
| §5 wiring | `a5958b83` | Sound |
| §6 signals | `936d82a7` | Concerns |
| §7 channels | `d09999e9` | Concerns |
| §8 coordination | `a468d516` | Sound, thin trigger tests |
| §9 runtimes | `933ccdb9` | Sound |
| §10 conversations | `6f5c2a94` | Concerns |
| §11 composition | `02816b77` | Concerns |
| #537 convoy-queue inputs | `1bd1a07d` to `26225982` | Concerns, one gate before merge |

**Overall: no blocker for opening the pull request.** The layering is real, not nominal. Four concerns should be fixed or recorded before merge. One gate (the #537 system lanes) must pass before #537 ships.

## §4 kernel, foundation, modtest — sound

- `kernel/` imports only `lib/cqrs`. No HTTP, Kubernetes or NATS. Matches D1.
- `foundation/state` holds the conversation, run and blob records and the generic contract (D6). `Stores` has no signal field. The signals stores are not reachable from it.
- Tests: kernel 100%, `modtest` host composes a module alone and refuses an absent one.

| Sev | Where | Issue | Fix |
|---|---|---|---|
| nit | `design.md:95` | The foundation list omits `claimants`, `capspec`, `inputqueue` and `adapterkit`. All four exist in `internal/foundation/`. `claimants` and `capspec` carry wiring concepts (who claims a source, what a capability holds) | Add them to D3's foundation list with the reason each is shared. Otherwise a reader sees wiring rules outside the wiring module |
| nit | `foundation/inputqueue/inputqueue.go:1` | A conversations concept (the input queue) lives in foundation. It is justified because signals, coordination and channels submit through it, but D3 does not say so | Record it in D6 beside the shared records |

## §5 wiring — sound

- Contract-only reach holds. `wiring/domain/{addressing,capability,configschema,expectedrefs}` is pure.
- The peers surface the other modules call (`ParseAddressing`, `ExpectedRefs`) is typed contract data with a sync Ask.
- Coverage is thin where logic is not: `wiring/handler` 17.3%, `wiring/trigger` 0% in the unit tier. Domain is 77 to 100%.

| Sev | Where | Issue | Fix |
|---|---|---|---|
| nit | `wiring/trigger` (0% unit) | A reconciler shell with no unit test. The envtest tier covers it, the unit tier does not | One test per reconciler that fakes the handler, or state that envtest owns it |

## §6 signals — concerns

- Layering is clean. The module owns `Signals`, `Cooldowns` and `Receipts` (`signals/store`). No other module imports its store.
- `signals/domain` mentions `api/v1alpha1` in comments only. No import.
- The `signals` start test and contract round-trip exist.

| Sev | Where | Issue | Fix |
|---|---|---|---|
| concern | `cmd/manager/httpapi/queries.go:60`, `state.go:418`, `server.go:109`, `server.go:208`, `cmd/manager/main.go:78` | The HTTP edge holds the signals module's own `Signals` collection and `CooldownBook` and reads them directly (`List`, `Watch`, `Stats`). `signals/open.go:15` says the collections go "to the module's entry, and to nothing else". The invariant says another module's state is reached through its query | Expose `ListSignals`, `WatchSignals` and `CooldownStats` as signals queries (contract types) and have the edge Ask. This is the same follow-up D9 declares, so record it there with this exact list |
| nit | `signals/domain` 50.9%, `signals/handler` 54.0%, `signals/trigger` 0% (unit) | Thin unit coverage. The consumer and ingest paths are carried by the envtest tier | Raise before the 90% changed-line floor judges it |

## §7 channels — concerns

- `channels/contract` carries `Message`, `Notice`, `EnqueueOp` and `FanOutThread` as plain data. `peers.go` in conversations reaches them by Send and Ask only.
- The token derivations sit with channels (`open.go:50-65`), so one place holds every adapter token's context. Good.

| Sev | Where | Issue | Fix |
|---|---|---|---|
| concern | `channels/open.go:14-99` | The facade re-exports `handler.OpQueue`, `handler.Op`, `handler.QueueStat` and `handler.Registry` as aliases. The edge then holds a handler struct with exported fields and every exported method. The import is "composition only" in form and a handler import in substance. `Op` and `QueueStat` are plain data and belong in `contract/` | Move `Op` and `QueueStat` into `contract`. Give the edge a narrow interface for the queue (`Pending`, `Stream`, `Ack`, `Done`) so the handler type is not nameable |
| nit | `channels/trigger` 36.4%, `channels/handler` 65.4% | Thin trigger and handler coverage in the unit tier | Same as above |

## §8 coordination — sound, thin trigger tests

- Cycle check, per-level budgets and the authorization-before-cascade rule are in `coordination/domain` and `handler/verbs.go`. Reach into conversations is through its contract.
- `assertion-changes.md` shows the duplicated acting-coordinator resolution collapsed to one copy with the pinning tests kept. Accepted.

| Sev | Where | Issue | Fix |
|---|---|---|---|
| concern | `coordination/trigger` 2.6% | The HTTP trigger (`trigger/http.go`, 336 lines, the largest file of the section) is nearly untested in the unit tier. `httpapi/coordinate_test.go` covers the edge, not this file | Add trigger tests for the status mapping, or move the response mapping into `handler` where it is tested |

## §9 runtimes — sound

- `Peers` reaches `CompileBound`, `ClassifyPod`, `StartBackoff` and `ReleaseIfDraining` through typed contract messages. A pod crosses the contract as raw JSON (`peers.go:88,109`), so the contract stays free of `k8s.io`.
- Pod building moved from one file into `domain/{startup,workspace,mediation,egress,drain}` and `handler/runtimepod`. Git cannot show a byte diff for the split files, so I relied on the unchanged pod tests. `podspec_test.go`, `egress_test.go`, `persistence_test.go`, `multirepoworkspace_test.go` and `membersharedworkspace_test.go` moved with at most four changed lines each, and they pass. The `domainpin_test.go` addition pins the moved rules.

| Sev | Where | Issue | Fix |
|---|---|---|---|
| nit | `conversations/handler/peers.go:88-120` | A pod is marshalled to JSON and back on every `ClassifyPod` and `ReleaseIfDraining` call, which the reconciler makes on each pass | Measure once. If it shows up, pass the few fields classification reads instead of the pod |
| nit | `runtimes/handler` 32.7% | Handler orchestration thinly covered | Raise with the handler tests |

## §10 conversations — concerns

- `conversations/handler/peers.go` is contract-only and every call is a sync Send or Ask. Wiring (`ParseAddressing`, `ExpectedRefs`), runtimes (`CompileBound`, `ClassifyPod`, `StartBackoff`, `ReleaseIfDraining`, `BuildPod`, `Backend`, `SnapshotExecution`) and channels (`Message`, `Notice`, `EnqueueOp`, `FanOutThread`, `DeleteOpPending`) are verified.
- A failed `ParseAddressing` degrades to "not a command" and is logged (`peers.go:50-57`). A failed `StartBackoff` returns zero and is logged. Both are deliberate and visible. A zero backoff on a wiring outage could mean a tight retry loop, see below.
- The identity rule holds for the member-result dedup id. It is the caller's `dedupID`, and `AppendMemberResult` resolves the parent by `ID` (`members.go:233-250`).

| Sev | Where | Issue | Fix |
|---|---|---|---|
| concern | `conversations/handler/peers.go:96-104` | `StartBackoff` returns zero when the runtimes module cannot answer. The start-failure backoff then vanishes exactly when something is failing, and the reconciler can retry tightly | Fall back to the domain constant of the last known wait, or return the error and let the caller requeue with its own floor |
| concern | `conversations/handler/router_test.go` `TestReopenNoticeReachesEveryBoundThread` | `assertion-changes.md` section A records that the phase is now persisted before the fan-out. That is a behaviour change. It is justified by neither #537 nor a recorded fix (`holdContinuity` is the only one) | Add it to the recorded-fixes list with its reason, or revert the order |
| nit | `conversations/handler` 35.2%, `conversations/trigger` 39.6% | The two largest sections (9,430 lines) have the thinnest unit coverage. The envtest tier carries them | The unit tier is the one the floor judges. Add tests for `work.go` and `workdone.go` branches |

## §11 composition and baseline deletion — concerns

- `layering.json` has no baseline field and `size-check.py` has no baseline option. A package listed nowhere fails as `unlisted`. Confirmed by running both.
- `cmd/manager` holds only composition. `httpapi` imports module roots, contracts and triggers. It imports no `domain`, `handler` or `store` package by path.

**The facade is sound in the narrow sense.** The three roots (`channels/open.go`, `signals/open.go`, `conversations/exports.go`) are the only non-contract entry the edge uses. They are small (99, 76 and 42 lines).

**It leaks in substance.** Aliases make handler and domain types nameable from the edge.

| Sev | Where | Issue | Fix |
|---|---|---|---|
| concern | `conversations/exports.go:12-22`, `channels/open.go:14-30`, `signals/open.go:49-60` | Aliases of `handler.Peers`, `handler.Outbox`, `handler.OpQueue`, `domain.CooldownBook`, `domain.Bounds` and `conversationtask.*Command` give the composition the module's internals under a root name. `breaker.go:39-60` builds `conversationsmod.Work` and `Outbox` inside the edge | Move the `*Command` types and the plain data into `contract`. Build `Work` and `Outbox` in the module's `Entry` and hand the edge a narrow interface. Record this with D9's per-module trigger follow-up |
| concern | `cmd/manager/httpapi` (10,369 lines with tests, 511 in `state.go`) | The edge still contains projections and decisions that D9 puts in module triggers. `closecascade.go` and `server_channel.go:157-215` compute cascades | Acceptable as declared. Keep the follow-up open and listed in the pull request |
| nit | `main.go`, `foundation.go`, `modules.go` | `foundation.go` holds `signalCollections` and passes the collection to the edge (see §6) | Fixed by the §6 fix |

## #537 conversation inputs on convoy queues — concerns

What I checked and found sound:

- **Queue contract.** `ClaimKey` is an optional interface (`KeyClaimer`) with `WaitingKey` (`KeyWaiter`) beside it. `Purge` is on `Transport`, removes the key's unsettled tasks and its convoy queue, and records no success. `inputqueue.Queue` is the one caller and refuses a bus without both interfaces (`ErrNoBus`).
- **Durability.** `in.conversation` is declared `NeverDrop`, no TTL, no dead-letter drop, its own `cbinputs` bucket, and an ack wait above the run limit. This matches invariants.
- **Idempotent submit.** The input id is the command id. `Settle` and `Hold` read a lost lease or a missing task as already done (`inputqueue.go:210-235`). A retried `/work/done` settles once.
- **Strict seriality.** `tryDispatch` (`work.go:184`) refuses while `Inflight` is set. `startQueuedRun` (`work.go:247`) re-reads after the claim and puts the input back when the conversation closed or started meanwhile. A decode failure holds the input.
- **Dual read.** `workdone.go:179-188` reads a task-less legacy run from the record's inputs. A legacy `Inflight` blocks the queue claim. `MarkLegacyRunProcessed` keeps the sweep from re-queueing a consumed input.
- **Busy ack.** `router.go:87` computes `busy` before the submit, so the new input does not count itself. A queue read error counts as busy (`inputqueue.go:312`), which errs toward the quieter ack.

| Sev | Where | Issue | Fix |
|---|---|---|---|
| concern | `inputmigration.go:60-95`, `foundation/state/legacy.go:103-109` | The sweep reads the record, submits, then clears by id with no re-check. A replica of the earlier release can dispatch input X as a legacy `Inflight` between the read and the clear. X is then queued and run by the legacy path, and `DropLegacyInputs` removes it from the record. The input runs twice during a rolling update | Re-evaluate `LegacyPendingInputs` inside the `Mutate` and clear only ids still pending. Submit idempotency does not help, because the legacy run never submits |
| concern | `inputqueue.go:77-84`, `work.go:259` | The queue key is the conversation `Name`. The invariant says system references hold the `ID`, and a name is reusable. Purge on delete closes the gap, and `wake` purges when the record is gone (`inputqueue.go:100`). A submit that lands after the delete and after a new life took the name waits for the new conversation | Key the queue on `ID`, or record in `invariants.md` why `Name` is safe and test the delete-then-recreate race |
| concern | tasks `6.1` to `6.4`, commit `26225982` | The three system lanes (restart durability, rollout with a legacy writer, ack-wait margin) are written and unverified. The commit message says so. The rollout lane is the only proof of the dual-read race above | Run the lanes and record the result before #537 ships. Do not tick tasks.md §6 on the WIP commit |
| nit | `design.md` D7 | The multi-input share was unmeasurable (no production history), so one input is one run by default. Batching is gone, which can mean more runs | The owner override covers task 1.1. Name the decision as unmeasured in the release note |
| nit | `inputmigration.go:37-39` | The sweep handler ignores the command context (`context.Background()`). It lists every conversation every 10 seconds (`sweeps.go:20`) for a release after migration is complete | Pass the context. Back off to a longer interval once a pass moves nothing |
| nit | `inputqueue.go:176-180` | An undecodable message is held and redelivered forever, because the queue never drops. One poison message logs each cycle | Log once per task uid, or park it with a long delay |

Behaviour changes recorded in `assertion-changes.md` section A are justified by #537, with the exception of the reopen ordering (§10 above). The busy-ack text change (`Noted` to `On it`) follows the queue answering the ack. No other doc or adapter references the strings.

## Contract surface and ownership summary

| Check | Result |
|---|---|
| Cross-module imports outside `contract/` in non-test code | none |
| `trigger/` importing handler, store or domain | none |
| Domain importing k8s, HTTP or NATS | none |
| Sync Send and Ask only across modules | holds in `conversations/handler/peers.go` and `signals/handler/peers.go` |
| Conversation, run and blob records in `foundation/state` | yes |
| Signals, Cooldowns, Receipts owned by `signals` | owned, but read directly by the edge (see §6) |
| Every module has `module_test.go` and a contract test | yes, all six |
| Baselines deleted, checks have no baseline option | confirmed |

## Findings to act on before the pull request merges

1. The migration sweep race (`inputmigration.go`).
2. The edge reading the signals collection and cooldown book directly.
3. The facade aliases of handler and domain types, recorded against D9's follow-up.
4. The reopen ordering change, recorded or reverted.
5. `StartBackoff` returning zero on a failed Ask.
6. #537 system lanes run and recorded.
7. The trigger and handler unit coverage thin spots (`coordination/trigger` 2.6%, `wiring/trigger` and `signals/trigger` 0%).
