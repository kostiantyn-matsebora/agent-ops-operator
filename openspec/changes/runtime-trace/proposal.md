## Why

A person watching a run in the console sees a spinner, an elapsed-time
counter, and at most one lifecycle line ("runtime starting"). That line can
sit unchanged for the whole wait.

The gap is worst during pod startup. The manager already knows *why* a pod
has not started — image pull, an unschedulable node, a missing volume.

That reason is only surfaced once the start deadline is exhausted and the
pod is reaped. Until then the person sees "runtime starting", however long
it takes. There is no way to tell a slow image pull from a hung scheduler.

The console also only ever draws the run's *latest* lifecycle fact. The two,
three or more events that already arrived are collapsed to a one-line
"N events" count the person cannot inspect until the run finishes.

**Out of scope, deliberately.** A true step-by-step trace of what the agent
is doing mid-run — which tool it is calling right now — would need the
runtime to report each tool and model call as it happens.

Today's runtime reports them batched with the work result, as
`docs/contracts/runtime.md` specifies. That contract is never edited
without the user's explicit, live approval (`.claude/rules/runtime-spec.md`).
No live approval is available to this change, run unattended.

This change closes the two gaps that are safely closable with data the
manager already holds. Live mid-run tool tracing is a follow-up that can
get that approval.

## What Changes

- A runtime pod that has not started yet emits a new `runtime.waiting`
  activity hop the moment the manager's reconciler observes a SPECIFIC
  reason — unschedulable, image unavailable, init container failed, volume
  unavailable — never the generic "still within its deadline" catch-all.
- The reason is carried verbatim, the moment it is observed, not only once
  the pod is later reaped for being overdue. The manager already computes
  this reason every reconcile. Today it is read only on the overdue path.
- Each pod's wait reason is reported once PER REASON, not once per reconcile
  tick. A change from "unschedulable" to "image unavailable" reports again.
  A repeat of the same reason the next tick adds no noise to the log.
- The console's in-flight run indicator (`WorkingCard`) shows the run's
  lifecycle events so far, not only the latest one. The facts behind
  today's "N events" count become visible without waiting for the run to
  finish.
- The console labels the new `runtime.waiting` hop in plain words, so
  "waiting — image unavailable: ..." replaces an unchanging "runtime
  starting" for as long as the condition holds.

## Capabilities

### New Capabilities

None. Both capabilities below already exist.

### Modified Capabilities
- `activity-telemetry`: a new hop, `runtime.waiting`, reporting a stuck
  pod's specific start reason before it is overdue, deduplicated by reason.
- `console-thread-live-cues`: the in-flight run indicator shows its
  lifecycle sequence so far, and renders the new `runtime.waiting` hop.

## Impact

### Code

| Area | File |
|---|---|
| Emit the new hop, dedup by pod | `platform/manager/internal/conversations/handler/reconciler_pod.go` |
| The new `Kind` constant | `platform/manager/internal/foundation/activity/event.go` |
| The new `ActivityEvent` kind | `platform/console/ui/sdk/src/api/types.ts` |
| Label, `WorkingRun` carries its events | `platform/console/modules/conversations/ui/src/model/run.ts` |
| `WorkingCard` renders the sequence | `platform/console/modules/conversations/ui/src/conversations/Entries.tsx` |

### Reference docs
- `docs/contracts.md` — the activity contract's hop table.
- `docs/concepts.md` — only if it names the activity kind vocabulary.
- `docs/console.md` — the working indicator's described behaviour.
- `docs/CHANGELOG.md`.

### Adopter site
- `docs/console-guide.md` — only if it describes the working indicator.
- No `installation.md` or `getting-started.md` impact. No new chart value.

### What this change never touches
- No file `channel-spec.md` or `runtime-spec.md` governs. The new hop comes
  entirely from the Pod object the manager already reads for its own
  reaping logic, never from anything a runtime or channel adapter reports
  over the wire.
- No new chart value, no new RBAC. The manager already has `get`/`watch` on
  the pods it owns.
