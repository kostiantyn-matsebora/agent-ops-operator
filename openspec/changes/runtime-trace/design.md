## Context

See `proposal.md` — Why. Two existing pieces this design builds on:

- `ClassifyStuckPod` (`platform/manager/internal/runtimes/domain/startup.go`)
  already computes a specific start reason — `Unschedulable`,
  `ImageUnavailable`, `InitContainerFailed`, `VolumeUnavailable`, or the
  generic `NotStarted` catch-all — every reconcile, not only once overdue.
  `reconciler_pod.go`'s `settleRuntimePod` already calls it every tick, via
  `ClassifyPod`, and today reads the result only on the overdue/reap path.
- `WorkingCard` (`platform/console/modules/conversations/ui/src/conversations/Entries.tsx`)
  and `workingRun()` (`platform/console/modules/conversations/ui/src/model/run.ts`)
  already group a run's activity events by `runId` and expose `{ elapsed,
  latest, count }`. The full group is computed internally and discarded —
  only the newest event survives into what the component renders.

## Goals / Non-Goals

**Goals:**
- Surface a stuck pod's specific start reason as soon as the manager itself
  knows it, not only once the start deadline passes.
- Let a person see every lifecycle event a working run has produced so far,
  not only the newest one.

**Non-Goals:**
- Mid-run tool or model call tracing (needs a runtime contract change — see
  proposal.md's "Out of scope").
- Any change to `WorkingCard`'s resting footprint. It stays one card of a
  fixed size — the fuller sequence is reached by expanding it, never by the
  card growing on its own.
- Any change to the start deadline, the reap logic, or `StartFailure`'s
  shape. This only adds an earlier READ of a value already computed.

## Decisions

### D1: Emit `runtime.waiting` from the existing reconcile tick, not a new watch

`settleRuntimePod` already fetches the Pod and calls `ClassifyPod` every
reconcile. Reading `cls.Failure` there and emitting an activity event needs
no new watch, no new RBAC, and no new call to the Kubernetes API.

**Alternative considered:** watch pod Events (`events.k8s.io`) for a richer
"Pulling image" / "Pulled" sequence.

Rejected. The manager holds no RBAC on that resource today, and
`wiring.md`'s RBAC posture grants nothing beyond what a feature strictly
needs. `ClassifyStuckPod`'s existing reasons already name the actual
blocker, with no new grant.

### D2: Filter out the generic `NotStarted` reason

`ClassifyStuckPod` falls back to `NotStarted` whenever no more specific
condition matches. Before the deadline, that is simply "still booting as
expected" — emitting it as a hop would relabel today's ordinary wait as an
anomaly. Only the four specific reasons (`Unschedulable`,
`ImageUnavailable`, `InitContainerFailed`, `VolumeUnavailable`) are hops.

### D3: Dedup by pod name, in memory, cleared on start or reap

A `sync.Map[string]string` field on `ConversationReconciler`, keyed by pod
name, holding the last reason emitted for that pod. Emit only on a change
from the stored value (including from empty). Delete the entry once
`cls.Started` or the pod is reaped.

**Alternative considered:** an annotation on the Pod itself. Rejected — it
would mean an extra `Patch` call on a resource the manager otherwise only
reads during this check, for a fact that is allowed to be lossy.

**Alternative considered:** no dedup, emit every tick while the condition
holds.

Rejected. The activity ring is bounded (10000 entries default). One stuck
pod re-announcing the same reason every reconcile would crowd out
unrelated telemetry during exactly the scenario an operator most needs the
rest of the log.

A manager restart loses the map and may re-announce a reason once. This
matches the activity ring's own declared-lossy contract (`activity-telemetry`)
— acceptable because the cost is one redundant line, never a missed one.

### D4: One new `Kind`, no new `Status`

`runtime.waiting` carries `Status: StatusOK`. It is ordinary status, like
`runtime.starting`, not a failure verdict — the pod may still start
normally, after an image pull that was merely slow, not stuck.

`Detail` carries the reason and message verbatim, exactly as `StartFailure`
already renders it for the reap path. The two surfaces then describe a
stuck pod identically.

### D5: `WorkingRun` carries its group's events, `WorkingCard` discloses them

`workingRun()` already computes `group.events` internally. Add a bounded
`events` field to the returned `WorkingRun` — the same list, no new fetch.

`WorkingCard` keeps its fixed-size resting state (`elapsed`, `latest`,
`count`), and gains a disclosure: a button toggling a small list. That list
renders `runEventRows()`-shaped rows from `events`, the same helper
`RunDetails` already uses for a finished run. No new data shape, no new
network call.

**Alternative considered:** always show the full list inline. Rejected —
contradicts the component's own documented "ONE card of a fixed size"
design, and a long image-pull wait could otherwise push many short-lived
lines into the transcript's fixed-height working card.

## Risks / Trade-offs

- **A flapping reason** (e.g. the scheduler retries and the pod bounces
  between `Unschedulable` and `NotStarted`) could still emit more than one
  hop. → Bounded by D2 and D3: `NotStarted` transitions are never emitted,
  so only a genuine reason-to-reason change produces a second hop, and a
  real flap is itself useful information.
- **The in-memory dedup map grows with concurrently-starting pods.** →
  Bounded by the existing admission caps (`MAX_ACTIVE_CONVERSATIONS`,
  `MAX_QUEUED_CONVERSATIONS`) that already bound how many pods can be
  starting at once, and entries are removed on start or reap.
- **A reader expects this to show mid-run tool activity**, since the change
  is named `runtime-trace`. → The proposal states the non-goal explicitly
  and names the contract-approval reason it is deferred.

## Migration Plan

Additive only. No field removed, no existing event's shape changed, no
new chart value, no new RBAC. Deploys as an ordinary manager and console
image bump. No rollback step beyond a normal image revert.
