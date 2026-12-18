## ADDED Requirements

### Requirement: A runtime container serves the run API
The runtime container SHALL serve, on loopback only, `POST /run`, `GET /run/{runId}`, `POST /run/{runId}/cancel`, `GET /ready` and `POST /shutdown`. A shared `runtime-host` library SHALL implement them, one implementation per language, and a vendor harness SHALL NOT implement them.

The library SHALL NOT be published as a package or an image, and both implementations SHALL pass the same conformance suite.

`POST /run` takes a run id and a work unit and answers `202` with a `Location`
naming `GET /run/{runId}` and a `Retry-After`. `GET /run/{runId}` answers
`running`, `completed` or `failed`, carries a `Retry-After` while `running`,
and carries the completion report once terminal. An unknown run id answers
`404`.

#### Scenario: A run is started and read
- **WHEN** `POST /run` carries a new run id
- **THEN** it answers `202` with a `Location` and a `Retry-After`
- **AND** `GET /run/{runId}` answers `running` with its own `Retry-After`
  until the unit ends

#### Scenario: The same run id reattaches
- **WHEN** `POST /run` repeats a run id the host already holds
- **THEN** it answers `202` with the same `Location` and starts no second run
- **AND** a `unit` that differs from the one already running is ignored,
  never compared and never refused — the held run keeps the unit it
  started with

#### Scenario: A second concurrent run is refused
- **WHEN** a run is `running` and `POST /run` carries a different run id
- **THEN** it answers `409` and the body names the running run id

#### Scenario: Terminal state is kept
- **WHEN** a run is `completed` or `failed`
- **THEN** `GET /run/{runId}` keeps answering the same until the next `POST /run`

#### Scenario: POST /run repeats a terminal run id
- **WHEN** `POST /run` carries the run id of the held run already `completed`
  or `failed`
- **THEN** it answers `202` with the same `Location` and the held terminal
  state, the same reattach as a still-`running` run — it starts no new run
  and the report already recorded is unchanged

#### Scenario: The report is trimmed once
- **WHEN** a harness returns a report over the published bounds
- **THEN** the host trims it to the bounds and the status carries the trimmed report

### Requirement: A cancel ends the run, and a harness that ignores it ends the process
`POST /run/{runId}/cancel` SHALL stop a running run and answer `202`. The
status SHALL then read `failed` with the reason `cancelled`. A cancel of a
finished run SHALL change nothing and answer `200` with its unchanged
status. A cancel of an unknown run id SHALL answer `404`.

The library SHALL answer the cancel, then give the harness one shared settle
window to return on its own.

When the harness has not stopped by the end of that window, the library
SHALL exit the process with a non-zero status, so `restartPolicy: OnFailure`
restarts the container. The run SHALL read `failed` with the reason
`cancelled` either way.

The settle window SHALL default to 5000 ms, the same bounded duration in
every language implementation. A shipped runtime SHALL NOT override it, and the
cancel call carries no value that could.

`restartPolicy: OnFailure` restarts the exited container in place, on the
same pod. The input-consumer exits the same way, so nobody renews the
claim meanwhile.

The bus-wide lease lapses and returns the input to Ready. The
input-consumer resumes its claim loop once it restarts, and with the same
consumer identity gets its own held unit back if it is still the one
claiming.

#### Scenario: A cancel ends the run
- **WHEN** a running run is cancelled
- **THEN** its status reads `failed` with the reason `cancelled` and no further turn is made

#### Scenario: A harness that ignores cancel ends the process
- **WHEN** a harness does not stop on a cancel
- **THEN** the harness process exits, the input-consumer exits the same way, and the claim is released once the lapsed lease returns the input to Ready

#### Scenario: A cancel after completion changes nothing
- **WHEN** a completed run is cancelled
- **THEN** it answers `200` and its status stays `completed`

#### Scenario: A cancel of an unknown run answers 404
- **WHEN** `POST /run/{runId}/cancel` names a run id the host does not hold
- **THEN** it answers `404` and starts no run

### Requirement: The host answers readiness and shutdown
`GET /ready` SHALL answer `200` once the harness reports its context usable.
`POST /shutdown` SHALL stop the harness and SHALL exit the process with `0`.

#### Scenario: Readiness waits for the context
- **WHEN** a continuation's durable context is still being restored
- **THEN** `GET /ready` does not answer `200`

### Requirement: A harness executes one unit behind a small in-process interface
The library SHALL call the harness in its own process. It calls
`execute(unit, signal)`, where the signal carries a cancel, and the harness
answers with exactly one `result`, `failed` or `cancelled` for each call. The
harness reports readiness once its context is usable.

A harness SHALL implement no heartbeat, no run timeout, no polling and no
manager protocol. Its tool vocabulary, its permission posture and how it keeps
context stay in the harness.

#### Scenario: A harness keeps its vendor session across units
- **WHEN** two units run one after the other in one pod
- **THEN** the harness is not restarted between them

#### Scenario: A harness that crashes mid-run
- **WHEN** the harness process dies while a run is `running`
- **THEN** the input-consumer fails the claim with the reason `harness-exited`, then exits non-zero so the kubelet restarts the harness container in place

### Requirement: The runtime container is named harness
The pod builder SHALL name the runtime container `harness`. The retired name `worker`
SHALL NOT appear as a container name or as a `ROLE` value.

#### Scenario: The pod carries a harness container
- **WHEN** a conversation's pod is built
- **THEN** its containers include `harness` and `input-consumer`, and none is named `worker`
