## MODIFIED Requirements

### Requirement: The specification states both parties

The specification SHALL state the manager's provisions and the runtime's
obligations as two named sections, each exhaustive for its party.

The manager's provisions SHALL include at least:

| Provision | Content |
|---|---|
| one pod per conversation | the manager creates one runtime pod per conversation and owns its lifecycle |
| serial dispatch | one inflight work unit per conversation, never two |
| the input-consumer | every pod runs one `input-consumer` container that claims, renews, times out and reports, the same for every runtime |
| context restoration | where the deployment checkpoints context, durable context is restored before `GET /ready` answers, and the `input-consumer` makes no `GET /work` before it |
| checkpoint ordering | the context is checkpointed before the host reports a run `completed`, so a recorded handle always names persisted context |
| start-deadline reaping | a pod that never starts is reaped at a deadline, freeing its admission slot |
| crash-loop reaping | a pod whose harness or `input-consumer` container keeps crashing is reaped once `CrashLoopBackOff` persists past a restart threshold, freeing its admission slot the same way |
| populated workspace | `/workspace` holds the resolved repositories, cloned by an init container before the runtime starts, with no git credential in the runtime container |
| start directory and agent file | the directory the agent starts in, and the absolute path of the resolved agent file when one is declared |
| environment | every variable in the environment table |

The runtime's obligations SHALL include at least: serve the run API on loopback (`POST /run`, `GET /run/{runId}`, `POST /run/{runId}/cancel`, `GET /ready`, `POST /shutdown`), execute the unit in the start directory, compose the tool allowlist as `toolsMode` directs, and return the completion report within the bounds.

A runtime SHALL NOT poll the manager, SHALL NOT heartbeat, and SHALL NOT decide its own idle exit. A runtime built on the shared `runtime-host` library writes only a harness.

**Repository checkout is neither party's obligation at run time.** An init
container of the `workspace-sync` capability populates `/workspace`
before the runtime starts. A runtime SHALL NOT clone, SHALL NOT read a git
credential and SHALL NOT expect `REPO_URL`, `REPO_REF` or any `GIT_*`
variable, all removed from the runtime contract.

#### Scenario: The checkout obligation is looked up

- **WHEN** a reader asks which party puts the repositories at `/workspace`
- **THEN** the specification names the workspace-sync init container as the party that clones them
- **AND** no page claims the runtime or the manager checks a repository out

#### Scenario: A continuation is promised

- **WHEN** a work unit carries a `runtimeContextId` in a deployment that
  checkpoints context
- **THEN** the specification guarantees the durable context was restored
  before `GET /ready` answered, and the `input-consumer` made no `GET /work`
  before then, so the handle names context the runtime can reach

### Requirement: The specification is exhaustive

The specification SHALL cover every field, every enum value, every bound and
every path the contract carries. A field present in the wire types and absent
from the specification is a specification defect.

Every work-unit field SHALL be stated: `runId`, `convo`, `threadId`,
`runtimeContextId`, `resumeSessionId` (deprecated, replaced by
`runtimeContextId`), `promptText`,
`promptFile`, `promptVars`, `agent`, `agentFile` (the absolute path of the resolved agent file, mutually exclusive with `agent`), `systemPrompt`, `allowedTools`,
`toolsMode`, `maxTurns`, `repoContext` (`omit` only, absent reads as `load`).

#### Scenario: A work unit carries both agent and agentFile

- **WHEN** a work unit carries both `agent` and `agentFile`
- **THEN** the runtime SHALL refuse it as a failed run naming both fields

Every report field SHALL be stated: `convo`, `runId`, `status`, `exitCode`,
`runtimeContextId`, `sessionId` (deprecated, replaced by
`runtimeContextId`), `continuity`,
`continuityReason`, `result`, `brief`, `turns[]` and `toolCalls[]`.

`resumeSessionId` and `sessionId` name the same retired concept on two
different messages, the work unit and the report. They differ because
each was retired where it already lived, on its own wire name, not
renamed to match the other.

Every entry field of the telemetry lists SHALL be stated: `model`,
`tokensIn`, `tokensOut`, `cacheReadTokens`, `cacheCreationTokens` and
`stopReason` on a turn, and `tool`, `server`, `durationMs` and
`resultBytes` on a tool call.

Every enum SHALL be stated with every value:

| Enum | Values |
|---|---|
| `status` | `succeeded`, `failed` — the manager treats any value other than `succeeded` as a failed run |
| `continuity` | `continued`, `new`, `unavailable` — absent means no claim |
| `toolsMode` | `merge`, `overwrite` |
| `repoContext` | `load`, `omit` — absent reads as `load` |

The telemetry bounds SHALL be stated with their refusal:

| Bound | Value |
|---|---|
| entries in `turns[]` | at most 200 |
| entries in `toolCalls[]` | at most 200 |
| any string field of either | at most 200 bytes |
| any integer field | not negative |

A report over any bound is refused WHOLE with `400` naming the field and the
bound it broke, never trimmed. This is the manager's own law for whatever
reaches `POST /work/done`.

The `runtime-host` library trims a harness's raw report to these same
bounds first, inside the runtime container.

A conforming submission therefore always arrives already within bound. The
refusal is the manager's own backstop for whatever still arrives over bound —
a runtime that skips the trim, or one `runtime-host` has not yet reached.

The environment table SHALL be split by container, then into always-present and
conditional variables, each conditional one naming its condition. The runtime
container SHALL NOT need `RUNTIME_IDLE_TTL_M` or `RUN_TIMEOUT_MS`, which only the
`input-consumer` reads.

The runtime SHALL NOT read `CONVO_ID` to poll, having no party to `GET /work`.
It stays on every container for `kubectl describe pod` parity, and carries no
privilege of its own — a plain identifier, not a credential.

`CONTROL_URL` is on the same footing. It still carries the manager's address
on the runtime container, for `kubectl describe pod` parity with every other
container. The runtime issues no call of its own to it.

`ROLE` on the runtime container SHALL be `harness`, replacing the retired
`worker` value — the container's own rename, not a wiring choice:

| Kind | Variables |
|---|---|
| always present, runtime container | `ROLE`, `CONVO_ID`, `CONTROL_URL`, `RUN_API_ADDR`, `WORKSPACE`, `HOME`, `MCP_CONFIG`, `POD_NAME` |
| always present, `input-consumer` container | `CONTROL_URL`, `CONVO_ID`, `POD_NAME`, `RUN_API_ADDR`, `RUNTIME_IDLE_TTL_M` |
| conditional, `input-consumer` container | `RUN_TIMEOUT_MS` (a limit resolves, from the release default or a runtime or profile entry) |
| conditional, runtime container | `START_DIR` (the conversation's `workingDir` resolves, otherwise the runtime starts in `WORKSPACE`), `AOPS_MCP_TOKEN` (the aops MCP server is bound and a coordinator resolves) |

`REPO_URL`, `REPO_REF`, `GIT_AUTH_TYPE`, `GIT_SSH_KEY` and `GIT_TOKEN` SHALL NOT
appear in the table. They are retired from the runtime contract.

The filesystem contract SHALL be stated: the workspace lives at `/workspace`
and is the value of `WORKSPACE`, the repositories are laid out as
`multi-repo-workspace` specifies, `$HOME` points at the live
context mount, and the composed MCP configuration is read from the path
`MCP_CONFIG` names.

#### Scenario: A field is looked up

- **WHEN** a reader looks up any field of the work unit or the report
- **THEN** the specification states its name, its type, its meaning and when
  it is present

#### Scenario: A report breaks a bound

- **WHEN** a reader asks what an over-bound report costs
- **THEN** the specification states the whole report is refused with `400`
  naming the field and the bound, result included, so a conformant runtime
  trims before posting

#### Scenario: A variable's container is asked

- **WHEN** a runtime author asks whether the runtime container receives `RUNTIME_IDLE_TTL_M`
- **THEN** the environment table answers that only the `input-consumer` container does

#### Scenario: A variable's presence is asked

- **WHEN** a runtime author asks whether an environment variable is always
  set
- **THEN** the environment table answers always-present or names the exact
  condition under which it appears

#### Scenario: A retired variable is looked up

- **WHEN** a runtime author asks for `REPO_URL` or `GIT_TOKEN`
- **THEN** the specification states they are retired and the runtime receives a populated `/workspace`

#### Scenario: The start directory is asked

- **WHEN** a runtime author asks where to start the agent
- **THEN** the specification answers `START_DIR` when present and `WORKSPACE` otherwise

#### Scenario: The repoContext field is looked up

- **WHEN** a reader looks up `repoContext`
- **THEN** the specification states it is optional, that only `omit` is ever sent, that absent reads as `load`, and which obligation governs it

### Requirement: CONVO_ID carries the conversation's identity

The `CONVO_ID` environment variable SHALL carry the conversation's `ID`
(`conversation-identity`), and SHALL NOT carry its name.

The `input-consumer` SHALL treat the value as OPAQUE. It is carried, compared
for equality and passed to `GET /work` as the `convo` parameter. It is never
parsed and never shown to a person as a name.

The runtime itself SHALL NOT read `CONVO_ID` to reach the manager, having no
party to `GET /work` at all.

The environment table still carries it on the runtime container, same as
every other container in the pod. A person reading `kubectl describe pod`
sees one consistent identity everywhere. It drives no call of the
runtime's own.

The manager SHALL resolve the `convo` parameter by `ID`. A value that is the
`ID` of no live conversation SHALL be refused with an error naming that
reason. It SHALL NOT be retried as a name.

The pod's own name, `POD_NAME`, is unchanged and is not the conversation's
identity.

#### Scenario: The runtime polls with the identity

- **WHEN** a runtime pod starts for a conversation named `alert-node-down-ns-2`
- **THEN** `CONVO_ID` holds that conversation's `ID` and the `input-consumer`'s
  `GET /work` sends it as `convo`

#### Scenario: A pod of a deleted conversation is refused

- **WHEN** a runtime pod survives its conversation's deletion and the
  `input-consumer` polls with the old `ID` after a new conversation took the
  same name
- **THEN** the manager refuses the poll with a reason naming the unknown
  conversation, and hands it none of the new conversation's work

#### Scenario: A runtime that treats the value as opaque needs no change

- **WHEN** a conformant runtime is run against a manager that sends the `ID`
- **THEN** it conforms unchanged with respect to `CONVO_ID`, having never read
  it itself — the serve-instead-of-poll requirement below is a separate,
  major-version change with its own conformance bar

## ADDED Requirements

### Requirement: A runtime serves the run API instead of polling
A runtime SHALL serve the run API of the `runtime-host` library and SHALL NOT
call `GET /work` or `POST /work/done`. The `input-consumer` container is the
only caller of the manager's work endpoints in a runtime pod.

The contract's major version SHALL be raised, because a runtime built for the
earlier version polls and is refused by the manager. The change log SHALL carry
the upgrade steps, including the container rename from `worker` to `harness`.

#### Scenario: An old polling runtime is refused by name
- **WHEN** a runtime that polls calls `GET /work` without a `consumer`
- **THEN** it is refused, exactly as the input-consumer capability's own
  "The manager serves the input-consumer" requirement specifies the `400`
  response and what it dispatches

#### Scenario: A third party builds on the host or serves the API itself
- **WHEN** a runtime author reads the specification
- **THEN** the specification names the run API and its conformance checklist, and the shared library is how this repository's own runtimes meet it

### Requirement: A pod whose container crash-loops is reaped

`restartPolicy: OnFailure` keeps a pod in phase `Running` through a
container's whole restart loop. Phase alone no longer says a pod is dead.

The manager SHALL treat a harness or `input-consumer` container still
`CrashLoopBackOff` past a restart threshold as an exited pod.

It SHALL delete the pod and fail the claim its run held at once, with no
delay. The pod is gone, so nothing will ever settle or renew it.

The restart threshold SHALL be the same for every runtime. It is read off
the kubelet's own container status, never a probe or a timer of the
manager's own.

One restart SHALL NOT be treated as a loop. A killed `input-consumer`
reattaching and a dead harness restarting are both the designed recovery,
not a failure.

#### Scenario: A crash-looping container is reaped

- **WHEN** a runtime pod's harness or `input-consumer` container restarts
  past the threshold and sits in `CrashLoopBackOff`
- **THEN** the pod is deleted and the claim its run held is failed at once,
  the same attempt-and-backoff ceiling as any other failed run governing
  whether it is retried

#### Scenario: A single restart is not a crash loop

- **WHEN** a harness or `input-consumer` container has restarted once and
  is running again
- **THEN** the pod is left alone, still counted against the cap, until
  either it starts failing its run or it crash-loops in turn
