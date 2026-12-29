## ADDED Requirements

### Requirement: A stuck pod reports its specific start reason before it is overdue

The manager SHALL emit a `runtime.waiting` activity event the moment its
reconciler observes a runtime pod has not started AND the reason is one of
the specific classifications — unschedulable, image unavailable, init
container failed, volume unavailable.

The generic catch-all reason (no specific condition matched, still within
the start deadline) SHALL NOT be emitted. It describes an ordinary wait, not
an anomaly.

The event SHALL carry `status: ok`, the conversation as `from`, the runtime
as `to`, and the reason and message verbatim in `detail`.

A given pod SHALL report a reason at most once per distinct value it takes
on. The SAME reason observed on a later reconcile SHALL NOT emit again. A
CHANGED reason SHALL emit again.

#### Scenario: An image pull is visible before the deadline

- **WHEN** a runtime pod's container is waiting on an unavailable image, well
  before its start deadline
- **THEN** a `runtime.waiting` event is emitted for that conversation with
  the image-unavailable reason, without waiting for the pod to be reaped

#### Scenario: The same reason does not repeat

- **WHEN** a pod's start reason is observed as unchanged across several
  reconciles
- **THEN** only the first observation emits a `runtime.waiting` event

#### Scenario: A reason change emits again

- **WHEN** a pod's start reason changes from unschedulable to image
  unavailable
- **THEN** a second `runtime.waiting` event is emitted carrying the new
  reason

#### Scenario: An ordinary boot emits nothing extra

- **WHEN** a pod has not yet started but no specific condition has failed
- **THEN** no `runtime.waiting` event is emitted for it
