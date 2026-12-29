## 1. The new hop — backend-developer

- [x] 1.1 Add `activity.KindRuntimeWaiting = "runtime.waiting"` beside
      `KindRuntimeStarting` in `internal/foundation/activity/event.go`.
      Verify: `go build ./...` in `platform/manager`.
- [x] 1.2 In `reconciler_pod.go`'s `settleRuntimePod`, before the overdue
      reap check, read `cls.Failure.Reason`. When it is one of
      `Unschedulable`, `ImageUnavailable`, `InitContainerFailed`,
      `VolumeUnavailable` (never `NotStarted`), and differs from the value
      last recorded for this pod, emit `runtime.waiting` with `Detail` set
      to the reason and message verbatim, and record the new value.
      Verify: a unit test per reason, and one asserting `NotStarted` emits
      nothing.
- [x] 1.3 Add the dedup map (`sync.Map[string]string` keyed by pod name) as
      a field on `ConversationReconciler`, cleared for a pod once
      `cls.Started` or the pod is reaped. Verify: a test that reconciles
      the same unchanged reason three times and asserts one event, then
      changes the reason and asserts a second, then starts the pod and
      asserts the entry is gone.

## 2. The console — frontend-developer

- [x] 2.1 `platform/console/ui/sdk/src/api/types.ts`'s `ActivityEvent.kind`
      is plain `string`, not a closed union, so there is nothing to add.
      Verified directly: `grep -n "kind: string" ui/sdk/src/api/types.ts`
      shows the field untyped-by-kind already.
- [x] 2.2 Add a label for `runtime.waiting` to `RUN_EVENT_LABELS` in
      `model/run.ts`, reading `detail` when present rather than a fixed
      string. Verify: a vitest case for `runEventLabel`.
- [x] 2.3 Add a bounded `events: ActivityEvent[]` field to `WorkingRun`,
      filled from `workingRun()`'s own `group.events`. Verify: a vitest
      case asserting `events` matches the group recomputed independently.
- [x] 2.4 Add a disclosure to `WorkingCard`: collapsed by default at its
      current fixed size, and when opened renders `runEventRows()`-shaped
      rows from `working.events`. No new network call. Verify: vitest
      cases for collapsed and opened, and a Playwright screenshot of the
      working tree read as a PNG (`visual-check.md`).

## 3. Unit tests — testing-specialist

- [x] 3.1 Run `go build ./... && go vet ./... && go test ./...` in
      `platform/manager`, with `KUBEBUILDER_ASSETS` set so the envtest
      suite runs. Verify: green, no skips. Confirmed: green except 5
      `runtimes/pi` env-overlay chart tests, reproduced as pre-existing by
      stashing this change's diff and rerunning on the unmodified tree.
- [x] 3.2 Run `npm run test:coverage` in `platform/console/ui`. Verify:
      green. Confirmed: 805 tests green across all 7 workspaces.

## 4. System tests — testing-specialist

- [x] 4.1 `docs/testing.md`: what the kubelet reports is system-tier
      material, since `runtime.waiting` is read from kubelet-written
      container status that envtest never populates (no kubelet). Extend a
      lane in `platform/manager/test/system/`: start a conversation whose
      pod references an image that cannot be pulled, assert a
      `runtime.waiting` event with the image-unavailable reason appears on
      `GET /activity` before the start deadline elapses, then let it reap
      normally. Verify: the lane passes against this working copy's tree.
      Confirmed: `TestRuntimeWaitingSurfacesAnUnpullableImageBeforeReap`
      (`runtimewaiting_test.go`) ran against a real k3d cluster in this
      session and passed in 48s. This session has a running cluster and
      Docker, so the cluster tier ran here directly rather than being
      dispatched.

## 5. Documentation — last

### Reference docs
- [x] 5.1 `docs/contracts.md`'s activity hop table: add `runtime.waiting`
      beside `runtime.starting`. Verify: the row names the emitter, the
      `from`/`to` nodes and when it fires. `runtime.starting` itself had no
      row yet, so both were added together — a reader could not place the
      new hop beside one that was not there.
- [x] 5.2 `docs/console.md`: the working indicator's described behaviour
      now includes the disclosure and the new label. Verify: a reader can
      tell the indicator shows more than its latest event. Added under
      "The thread pane" — this card had no description there at all before
      this change.
- [x] 5.3 `docs/CHANGELOG.md`: one entry under the next unreleased version.
      Verify: names both the new hop and the console disclosure.

### Adopter site
- [x] 5.4 `docs/console-guide.md`: confirmed it does not describe the
      working indicator at this level of detail (only an alt-text mention
      of the "Working" inbox scope, a different concept). No change
      needed.
- [x] 5.5 Run the publication and retired-vocabulary guards. Verify: both
      pass. Confirmed: `publication-guard.py` and
      `retired-vocabulary-guard.py` both report clean, and
      `rules_compliance.py` over every tracked markdown file shows no new
      violation from this change's own edits. `docs-generate.py --check`
      also confirms every generated block is unaffected.
