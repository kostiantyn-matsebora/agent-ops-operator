## ADDED Requirements

### Requirement: The input-consumer owns the manager protocol
Every runtime pod SHALL run one `input-consumer` container, the same image for
every runtime. It SHALL claim its conversation's next input with `GET /work`,
start it on the runtime container with `POST /run`, and report with
`POST /work/done` or `POST /work/failed`.

A runtime SHALL NOT poll the manager.

The `consumer` identity every call above carries SHALL be the container's own
`POD_NAME`, the value a restart reclaims its held claim by.

#### Scenario: The same container serves every runtime
- **WHEN** two runtimes of different vendors are provisioned
- **THEN** both pods carry the same `input-consumer` image

### Requirement: The input-consumer makes no claim before the harness is ready
The `input-consumer` SHALL poll `GET /ready` on the runtime container and
SHALL make no `GET /work` call until it succeeds, retrying a failing poll
rather than treating it as an answer. Context restoration, where the
deployment checkpoints it, happens behind that same success.

#### Scenario: The harness takes several polls to become ready
- **WHEN** `GET /ready` fails more than once before it succeeds
- **THEN** the consumer polls it each time and claims nothing until it succeeds

### Requirement: A held input is renewed while its run goes on
While a run reads `running`, the `input-consumer` SHALL call `POST /work/renew`
after every status poll. It SHALL poll at the smaller of the runtime's
`Retry-After` and one third of the `leaseMs` the manager returned.

#### Scenario: A long run is held
- **WHEN** a run lasts longer than the bus-wide lease
- **THEN** renewals continue and the input is not delivered again

#### Scenario: A long Retry-After does not starve a renewal
- **WHEN** the runtime answers a `Retry-After` longer than a third of the lease
- **THEN** the next poll and renewal still come within a third of the lease

#### Scenario: A lost claim ends the run
- **WHEN** `POST /work/renew` answers `409`
- **THEN** the consumer cancels the run and reports nothing for it

### Requirement: A run past its limit is cancelled and failed
The `input-consumer` SHALL give each run `RUN_TIMEOUT_MS`. Past it, or on a
`failed` status, it SHALL cancel the run, wait until the status leaves
`running`, and call `POST /work/failed` with the reason. It SHALL NOT call
`POST /work/failed` while the run may still be running.

A dead harness container SHALL fail the claim with the reason
`harness-exited`, counted against the same attempt ceiling as a timeout.

#### Scenario: A timeout cancels before it fails
- **WHEN** a run is still `running` at `RUN_TIMEOUT_MS`
- **THEN** the consumer cancels it, sees it stop, and then reports `timeout`
- **AND** the input is delivered again after a delay

#### Scenario: A dead harness fails the claim
- **WHEN** the harness container exits while the consumer holds a claim for it
- **THEN** the consumer reports `harness-exited` and exits non-zero itself
- **AND** the kubelet restarts the pod's containers, and the input is delivered again after a delay

#### Scenario: Attempts are bounded
- **WHEN** a run times out on every attempt
- **THEN** the input dead-letters after the family's attempt ceiling
- **AND** the conversation records each failed attempt with its number and the person is told after the last

### Requirement: RUN_TIMEOUT_MS resolves profile, then runtime, then default
The manager SHALL set `RUN_TIMEOUT_MS` on the `input-consumer` container
whenever a value resolves. The release-wide default resolves unless a
`RUN_TIMEOUT_MS` entry in the chosen `AgentRuntime`'s own env overrides it.
A `RUN_TIMEOUT_MS` entry in the `AgentProfile`'s own env overrides the
runtime's in turn.

With no release-wide default configured and no override, the manager SHALL
set none. The `input-consumer` SHALL then fall back to its own built-in
ceiling.

#### Scenario: Nothing overrides the default
- **WHEN** neither the runtime nor the profile carries a `RUN_TIMEOUT_MS` entry
- **THEN** the input-consumer container carries the release-wide default

#### Scenario: No value resolves at all
- **WHEN** the release-wide default is unset and neither the runtime nor the
  profile carries a `RUN_TIMEOUT_MS` entry
- **THEN** the manager sets no `RUN_TIMEOUT_MS` on the container
- **AND** the input-consumer uses its own built-in ceiling instead

#### Scenario: A profile raises the limit for one route
- **WHEN** a profile's own env names `RUN_TIMEOUT_MS`
- **THEN** every pod built from it uses that value, over the runtime's own entry and the release-wide default

### Requirement: A restarted input-consumer reattaches
A consumer that restarts while its run goes on SHALL ask `GET /work` with its
identity and SHALL receive the unit it already holds. It SHALL then reattach by
the run id with `POST /run` and SHALL NOT start the run a second time.

#### Scenario: The container restarts mid-run
- **WHEN** the consumer restarts while a run is `running`
- **THEN** `GET /work` returns the same unit and run id, `POST /run` reattaches, and renewals resume

#### Scenario: The claim lapsed while the consumer was down
- **WHEN** a reattached consumer's renewal is refused as lost
- **THEN** it cancels the run and claims again

### Requirement: The input-consumer decides the pod's idle exit
The `input-consumer` SHALL decide the exit after `RUNTIME_IDLE_TTL_M` minutes
without work. It SHALL exit only while it holds no claim and SHALL abandon its
pending `GET /work` first. To end the pod it SHALL call `POST /shutdown` on the
runtime container before it exits.

#### Scenario: An idle pod exits
- **WHEN** no input arrives within the idle limit
- **THEN** the consumer abandons its pull, shuts the runtime container down, and exits

#### Scenario: An input arrives as the pod exits
- **WHEN** the manager claims an input for a pull the consumer already abandoned
- **THEN** the input returns to Ready at once and a new pod runs it

### Requirement: The manager serves the input-consumer
`GET /work` SHALL require a `consumer` and SHALL return `leaseMs`. Without a
`consumer` it SHALL answer `400` naming the contract version.

`POST /work/renew` takes the conversation, the run id and the consumer and
SHALL extend the claim held for them, on any replica. The claim's lease token
SHALL NOT be sent to the pod.

| Status | Meaning |
|---|---|
| `200` | The lease is extended, and `leaseMs` is returned |
| `400` | The conversation, run id or consumer is missing |
| `404` | The conversation does not exist |
| `409` | The claim is lost, or the run id or consumer is not the inflight run's. The body names the reason |

The `409` body carries a `reason` of `lease-lost` (the claim lapsed or was taken,
or nothing is inflight), `wrong-run` or `wrong-consumer`.

`POST /work/failed` takes the conversation, the run id, the consumer and a
reason. It SHALL fail the claim, with a delay the manager chooses, and clear the
inflight run. The request SHALL carry no delay.

| Status | Meaning |
|---|---|
| `200` | The claim is failed, and the attempt is recorded |
| `400` | A field is missing, or the reason is not a lower-case word with dashes |
| `404` | The conversation does not exist |
| `409` | The claim is lost, or the run id or consumer is not the inflight run's. The body names the reason |

`POST /work/done` gains the same `consumer` check. A report naming one that
does not hold the claim answers `409` with the reason, same as `renew` and
`failed`. A report with no `consumer` is accepted and checked against the run id alone,
unchanged from before this change, for compatibility.

| Status | Meaning |
|---|---|
| `200` | The report is recorded, or was already recorded by an earlier retry |
| `400` | The body is invalid, or a reported field is missing or over its bound |
| `404` | The conversation does not exist |
| `409` | The claim is lost, or the run id or consumer is not the inflight run's. The body names the reason |

The `409` body carries the same `reason` vocabulary as `renew` and `failed`:
`lease-lost`, `wrong-run` or `wrong-consumer`.

The refusal of an old runtime is on `GET /work` only. A runtime that polls for
itself never gets a claim, so it holds no run to report on `done`.

The one caller that still lacks a `consumer` is a pod whose claim on `/work`
predates the rollout. `/work` already refuses it a fresh claim or a renewal.
Its one already-claimed run is still let to report once.

#### Scenario: A renewal on another replica
- **WHEN** the claim was made on replica A and the renewal lands on replica B
- **THEN** it answers `200`

#### Scenario: A renewal of the wrong run
- **WHEN** `POST /work/renew` names a run id that is not the inflight run
- **THEN** it answers `409` and names the reason

#### Scenario: An old polling runtime is refused
- **WHEN** a runtime calls `GET /work` with no `consumer`
- **THEN** the manager answers `400` naming the contract version and dispatches nothing

#### Scenario: A failure returns the input to the queue
- **WHEN** `POST /work/failed` names the inflight run
- **THEN** the inflight run is cleared, the failed attempt is recorded with its number, and the input is delivered again after a delay
