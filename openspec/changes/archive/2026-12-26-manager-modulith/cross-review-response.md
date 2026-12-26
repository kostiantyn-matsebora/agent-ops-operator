# Cross-review response — manager-modulith (§11.4)

The review is `cross-review.md`. Its verdict stands: no blocker for opening the
pull request. This records the disposition of every finding.

One is fixed here (5). Two are resolved by facts the review did not have (4, 7).
Three are deferred or declared follow-ups (1, 2, 3). The #537 gate is the running
system pack (6).

## Findings

| # | Finding | Disposition |
|---|---|---|
| 1 | Migration sweep race | Deferred to the fixing loop, with the rollout lane as proof |
| 2 | The edge reads signals' state directly | D9 follow-up |
| 3 | The facades leak handler/domain types | D9 follow-up |
| 4 | Reopen ordering change unjustified | Already justified, resolved |
| 5 | `StartBackoff` returns zero on a failed Ask | FIXED |
| 6 | The #537 system lanes are unverified | The running system pack is the gate |
| 7 | The queue is keyed on `Name`, not `ID` | Safe by construction, resolved |

## 1 — the migration sweep race

The concern is real. The sweep submits from a `List` snapshot, then clears by id
without re-checking. A legacy replica can dispatch the same input in between.

The suggested fix cannot submit inside the `Mutate`. `inputqueue.Submit` calls
`wake`, which itself `Mutate`s the same record. Submitting inside the sweep's
`Mutate` nests that lock.

A correct atomic fix needs its own design. It is deferred to the fixing loop
rather than patched blind during integration.

The proof is the rollout lane (task 6.2). It finds every input run once while a
legacy replica still appends. The serial execution and the run-record dedup
mitigate the narrow window. The lane result decides whether the residual race
needs the atomic fix before merge.

## 2 and 3 — the composition edge

The edge (`cmd/manager/httpapi`) reads signals' `Signals`/`CooldownBook` directly.
The re-exports alias handler/domain types. Both are the transitional facade D9
describes.

The follow-up distributes the HTTP handlers into each module's `trigger/`. The
direct state reads become signals queries. Plain data (`Op`, `QueueStat`, the
`*Command` types) moves to `contract/`.

The layering check passes today because `main` may import a module's composition
layer. Recorded as the D9 follow-up, not a blocker.

## 4 — the reopen ordering

The justification is already in `assertion-changes.md`. A notice must never
describe a phase the store does not hold yet.

Persisting the phase before the fan-out is a correctness fix, not an unrecorded
behavior change. Resolved.

## 5 — `StartBackoff` zero on a failed Ask

Fixed. `Peers.StartBackoff` now returns `startBackoffReadFallback` when the query
fails. That is the runtimes base floor, 30s. A failing read never hot-loops a
conversation whose starts are failing.

`peers_test.go` pins the fallback and the normal read.

## 6 — the #537 system lanes

Nothing to change in the tree. The lanes cannot be judged from a read of the
code: the running system pack (rollout, long-run and reopen lanes) is the gate,
and its result is recorded in `system-final-run.md`. A lane that fails there
reopens this finding.

## 7 — the queue keyed on `Name`

Safe by construction. `Name` is unique among live records, so a recreate cannot
happen while the old record exists.

The delete finalizer purges the queue (`reconciler_lifecycle.go`) before it
removes the finalizer. The record is deleted only after that. A new life under
the same name starts with a clean queue.

`inputqueue.wake` also purges when a submit lands on a deleted record
(`ErrNotFound`). The delete-then-recreate race the review names cannot occur.
Resolved.

## Smaller items

- Thin trigger coverage: the review ran without `KUBEBUILDER_ASSETS`, so the
  envtest-backed trigger tests did not run. The §12 numbers with envtest are
  authoritative (`channels/trigger` 58%, `wiring/trigger` 59%, `signals/trigger`
  72%). The triggers are thin reconciler wrappers.
- D3's foundation list now names `claimants`, `capspec`, `inputqueue`,
  `reconcilers`, `httpmux`, and drops the deleted `namespace`.
- The sweep listing every conversation each tick after migration is done is a
  minor optimization, deferred.
- A poison input settles on failure through `/work/done`. A failure is final, so
  it is not redelivered forever. The long-run lane (6.3) pins the ack-wait case.
- The D7 multi-input share was recorded as option A. The demo cluster has no run
  history to measure.
