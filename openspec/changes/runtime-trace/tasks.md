## 1. The new hop — backend-developer

- [ ] 1.1 Add `activity.KindRuntimeWaiting = "runtime.waiting"` beside
      `KindRuntimeStarting` in `internal/foundation/activity/event.go`.
      Verify: `go build ./...` in `platform/manager`.
- [ ] 1.2 In `reconciler_pod.go`'s `settleRuntimePod`, before the overdue
      reap check, read `cls.Failure.Reason`. When it is one of
      `Unschedulable`, `ImageUnavailable`, `InitContainerFailed`,
      `VolumeUnavailable` (never `NotStarted`), and differs from the value
      last recorded for this pod, emit `runtime.waiting` with `Detail` set
      to the reason and message verbatim, and record the new value.
      Verify: a unit test per reason, and one asserting `NotStarted` emits
      nothing.
- [ ] 1.3 Add the dedup map (`sync.Map[string]string` keyed by pod name) as
      a field on `ConversationReconciler`, cleared for a pod once
      `cls.Started` or the pod is reaped. Verify: a test that reconciles
      the same unchanged reason three times and asserts one event, then
      changes the reason and asserts a second, then starts the pod and
      asserts the entry is gone.

## 2. The console — frontend-developer

- [ ] 2.1 Add `runtime.waiting` to `ActivityEvent`'s kind union in
      `platform/console/ui/sdk/src/api/types.ts`. Verify: `tsc` in the SDK
      package.
- [ ] 2.2 Add a label for `runtime.waiting` to `RUN_EVENT_LABELS` in
      `model/run.ts`, reading `detail` when present rather than a fixed
      string. Verify: a vitest case for `runEventLabel`.
- [ ] 2.3 Add a bounded `events: ActivityEvent[]` field to `WorkingRun`,
      filled from `workingRun()`'s own `group.events`. Verify: a vitest
      case asserting `events` matches the group recomputed independently.
- [ ] 2.4 Add a disclosure to `WorkingCard`: collapsed by default at its
      current fixed size, and when opened renders `runEventRows()`-shaped
      rows from `working.events`. No new network call. Verify: vitest
      cases for collapsed and opened, and a Playwright screenshot of the
      working tree read as a PNG (`visual-check.md`).

## 3. Unit tests — testing-specialist

- [ ] 3.1 Run `go build ./... && go vet ./... && go test ./...` in
      `platform/manager`, with `KUBEBUILDER_ASSETS` set so the envtest
      suite runs. Verify: green, no skips.
- [ ] 3.2 Run `npm run test:coverage` in `platform/console/ui`. Verify:
      green.

## 4. System tests — testing-specialist

- [ ] 4.1 `docs/testing.md`: what the kubelet reports is system-tier
      material, since `runtime.waiting` is read from kubelet-written
      container status that envtest never populates (no kubelet). Extend a
      lane in `platform/manager/test/system/`: start a conversation whose
      pod references an image that cannot be pulled, assert a
      `runtime.waiting` event with the image-unavailable reason appears on
      `GET /activity` before the start deadline elapses, then let it reap
      normally. Verify: the lane passes against this working copy's tree.
      The cluster tier is dispatched in a remote session.

## 5. Documentation — last

### Reference docs
- [ ] 5.1 `docs/contracts.md`'s activity hop table: add `runtime.waiting`
      beside `runtime.starting`. Verify: the row names the emitter, the
      `from`/`to` nodes and when it fires.
- [ ] 5.2 `docs/console.md`: the working indicator's described behaviour
      now includes the disclosure and the new label. Verify: a reader can
      tell the indicator shows more than its latest event.
- [ ] 5.3 `docs/CHANGELOG.md`: one entry under the next unreleased version.
      Verify: names both the new hop and the console disclosure.

### Adopter site
- [ ] 5.4 `docs/console-guide.md`: confirm whether it describes the working
      indicator and update it if so, or record that it does not and needs
      no change. Verify: the page, if it covers this, matches current
      behaviour.
- [ ] 5.5 Run the publication and retired-vocabulary guards. Verify: both
      pass.
