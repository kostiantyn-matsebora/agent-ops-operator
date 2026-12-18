---
title: AgentRuntime specification
permalink: /contracts/runtime/
description: >-
  The versioned, normative specification of what an AgentRuntime image owes
  the manager, and what the manager owes it — for building a runtime
  agent-ops does not ship.

next:
  eyebrow: Reference
  title: Every AgentRuntime field
  body: >-
    The kind's own spec page — a commented example and every field, in the
    sidebar's CRDs group.
  url: /agent-ops-operator/crds/agent-runtime/
---

**Version 6.0.0**

This specification gives everything necessary to build and maintain an
`AgentRuntime` — a harness agent-ops does not ship.

A runtime pod runs two containers for the work:

| Container | Is | Talks to |
|---|---|---|
| `input-consumer` | the queue consumer. One image for every runtime | the manager, and the harness over loopback |
| `harness` | the runtime. It executes a unit and reports what happened | nothing but the input-consumer, over its [run API](#run-api) |

The `input-consumer` claims work, starts each run, keeps the claim alive,
times a run out, reports the result and ends the pod when it goes idle. A
harness never polls, heartbeats, times out or calls the manager.

## Conventions

MUST / MUST NOT / SHOULD / MAY follow RFC 2119. Every requirement carries
a stable ID, prefixed by the section it belongs to:

| Prefix | Section |
|---|---|
| `API-n` | `GET /work` and the `/work/*` reports, made by the input-consumer |
| `RUN-n` | the [run API](#run-api) a harness serves |
| `LC-n` | [Lifecycle](#lifecycle) |
| `RT-n` | [Runtime's obligations](#runtimes-obligations) |
| `MGR-n` | [Manager's provisions](#managers-provisions) |
| `SEC-n` | [Security posture](#security-posture) |
| `COMPAT-n` | [Compatibility](#compatibility) |

## GET /work

The input-consumer long-polls for this conversation's next work unit.

`GET $CONTROL_URL/work?convo=$CONVO_ID&consumer=$POD_NAME&wait=25`

| Param | Required | Meaning |
|---|---|---|
| `convo` | yes | The `Conversation` to poll for. |
| `consumer` | yes | The consumer's identity, its pod name. The claim is held under it. |
| `pod` | no | This pod's own name, logged by the manager. |
| `wait` | no | Seconds to block. Clamped to 30 server-side — a consumer asking for more still gets at most 30. |

| Status | Body |
|---|---|
| `400` | `{"error": "<message>"}` — `convo` or `consumer` was missing. A missing `consumer` names contract 6.0.0, which is how a runtime of an older contract learns it is refused. |
| `204` | No work yet. Not an error. |
| `200` | A work unit, below, plus a top-level `leaseMs`: how long the claim lasts without a renewal. |

A repeat ask by the consumer that already holds a claim returns the same
unit and `runId`, and claims nothing more. That is how a restarted
consumer gets its held unit back.

**Example — `200`:**

```json
{"runId": "r-7f2a", "convo": "convo-abc12", "agent": "release-notes",
 "allowedTools": "Bash,Read", "toolsMode": "merge", "maxTurns": 40}
```

### Work unit

<!-- generated: struct-table file=platform/manager/internal/dispatch/dispatch.go struct=WorkUnit -->

| Field | Type | Required | Description |
|---|---|---|---|
| `runId` | `string` | **yes** | A unique id for this unit, echoed back in the completion report. |
| `convo` | `string` | **yes** | The Conversation this unit belongs to, by its ID — a runtime that echoes this field back on its completion report (rather than its own CONVO_ID env var) must still resolve, since /work/done looks the report's convo up strictly by ID. |
| `threadId` | `string` |  | The bound channel's thread id, present only for a conversation bound to exactly one channel. |
| `runtimeContextId` | `string` |  | The runtime's OWN handle for this conversation's accumulated context, echoed back from the last run. |
| `resumeSessionId` | `string` |  | The former name of `runtimeContextId`, sent alongside it for ONE release so a runtime image can be upgraded independently of the manager. |
| `promptFile` | `string` |  | A path under WORKSPACE to render, when the profile supplies its own prompt file. |
| `promptText` | `string` |  | The fully rendered prompt, when the manager rendered it from a built-in template. |
| `promptVars` | `map[string]string` |  | The set of template variables rendered into `promptFile`. |
| `agent` | `string` |  | The agent definition's name, for the runtime to resolve from the checked-out repository. |
| `agentFile` | `string` |  | The resolved agent file's absolute path under /workspace, carried instead of `agent`, never beside it: a work unit carries one or the other. |
| `systemPrompt` | `string` |  | Inline role text the runtime APPENDS to the agent's system prompt. |
| `allowedTools` | `string` |  | The wiring's half of the tool allowlist, comma-separated. |
| `toolsMode` | `string` |  | "merge" or "overwrite", directing how `allowedTools` composes with the agent definition's own declared tools. |
| `maxTurns` | `integer` |  | The profile's turn budget for this run, when set. |
| `turnLimit` | `integer` |  | A HARD ceiling on the model turns of this run, set only when the manager imposes one (a coordinator's `limits.maxMemberTurns`). |
| `repoContext` | `string` |  | "omit" when the conversation's wiring asks the runtime to load none of the repository context (member-repo-context). |

<!-- /generated -->

`resumeSessionId` is **deprecated** — the former name of `runtimeContextId`,
sent alongside it for one release. `toolsMode` is `merge` or `overwrite` —
see [Composing the allowlist](#composing-the-allowlist).

| ID | Requirement |
|---|---|
| `API-1` | The input-consumer MUST long-poll this endpoint, naming itself in `consumer`, while able to accept work. `204` is not an error. A harness MUST NOT call it. |
| `API-2` | Exactly one of `promptFile`/`promptText` is set. |
| `API-3` | Where continuity is possible for the deployment, context named by `runtimeContextId` MUST already be restored before the harness reports ready, so before any unit reaches it. |
| `API-3.1` | A unit carrying `runtimeContextId` MUST run in the context that handle names, whatever the unit's framing — a reply, a task (a Coordinator member's result is one), a job, or a signal's alert or recurrence. The model MUST see the conversation's earlier turns, and the runtime MUST NOT answer from a fresh context or report a different handle for the unit. A context that cannot be reached is reported as `continuity: unavailable`, never replaced silently. |

## POST /work/done

The input-consumer reports a finished run's outcome, which closes out the inflight unit.

`POST $CONTROL_URL/work/done`

| Status | Body |
|---|---|
| `200` | `{"ok": true}`. A repeat of a report already recorded answers `200` too. |
| `400` | `{"error": "<message>"}` — malformed JSON, or a [bound](#bounds) exceeded (message names the field and the bound broken). Whole report refused, never trimmed. |
| `404` | `{"error": "<message>"}` — `convo` names no `Conversation`. |
| `409` | `{"error": "<message>", "reason": "lease-lost" \| "wrong-run" \| "wrong-consumer"}` — the claim is not held by this run and consumer. Nothing is recorded and the input runs again. A report that names no `consumer` skips this check, for compatibility. |
| `500` | `{"error": "<message>"}` — transient, not a runtime fault. Retrying the same report is not refused. |

**Example — request:**

```json
{"convo": "convo-abc12", "runId": "r-7f2a", "status": "succeeded",
 "runtimeContextId": "ctx-91c3", "continuity": "continued",
 "result": "Opened PR #482.", "brief": "Drafted the v2 release notes."}
```

### Completion report

<!-- generated: struct-table file=platform/manager/internal/httpapi/server.go struct=workDone -->

| Field | Type | Required | Description |
|---|---|---|---|
| `convo` | `string` | **yes** | The Conversation this report is for. |
| `consumer` | `string` |  | The input-consumer that held the run, the same identity it claimed and renewed under. |
| `runId` | `string` | **yes** | The unit's own id, round-tripped. |
| `status` | `string` | **yes** | "succeeded" or "failed". |
| `exitCode` | `integer` |  | The process exit code, when the runtime has one to report. |
| `runtimeContextId` | `string` |  | The handle for the context this run leaves behind — the one to continue next time. |
| `sessionId` | `string` |  | The retired spelling, accepted for one release so an older runtime image keeps working. |
| `continuity` | `string` |  | Continuity says what happened to the context this run was asked to continue: "continued", "new", or "unavailable" (a new one was needed because the named context could not be reached). |
| `continuityReason` | `string` |  | Free text from the runtime explaining why a context could not be continued. |
| `result` | `string` |  | The run's answer. |
| `brief` | `string` |  | What the runtime extracted as this conversation's one- or two-sentence description (design D-I) — a contract field, never a parsed section of `result`. |
| `turns` | `[]Turn` |  | One entry per model call this run made, bounded in count and field size (workreport.go). |
| `toolCalls` | `[]ToolCall` |  | One entry per tool call this run made, bounded in count and field size (workreport.go). |

<!-- /generated -->

`sessionId` is **deprecated** — the former spelling of `runtimeContextId`,
accepted for one release.

#### Turns

<!-- generated: struct-table file=platform/manager/internal/httpapi/workreport.go struct=Turn -->

| Field | Type | Required | Description |
|---|---|---|---|
| `model` | `string` |  | The model the call went to, as the runtime names it. |
| `tokensIn` | `integer` |  | Every input token the call consumed, cache reads included, as far as the vendor reports them. |
| `tokensOut` | `integer` |  | The output tokens the call produced. |
| `cacheReadTokens` | `integer` |  | The part of `tokensIn` served from the provider's prompt cache. |
| `cacheCreationTokens` | `integer` |  | The part of `tokensIn` written INTO the provider's prompt cache by this call — where a cache a later turn reads was made. |
| `stopReason` | `string` |  | Why the model stopped: end of turn, tool use, max tokens. |

<!-- /generated -->

#### Tool calls

<!-- generated: struct-table file=platform/manager/internal/httpapi/workreport.go struct=ToolCall -->

| Field | Type | Required | Description |
|---|---|---|---|
| `tool` | `string` | **yes** | The tool's name in the agent-ops vocabulary: `Bash`, `Read`, or `mcp__<server>__<tool>`. |
| `server` | `string` |  | The MCP server the call reached. |
| `durationMs` | `integer` |  | The wall time from the call to its result. |
| `resultBytes` | `integer` |  | The size of the result the tool returned. |

<!-- /generated -->

| ID | Requirement |
|---|---|
| `API-4` | `turns[]`/`toolCalls[]` MUST be trimmed to the [bounds](#bounds) before they are posted. The run API's library does it (`RUN-4`). |
| `API-5` | `runtimeContextId`/`brief` are LATEST-WINS. Absent leaves the stored value untouched. |
| `API-6` | `turns[]`/`toolCalls[]` become one activity hop each (`model.call`/`tool.call`), never written to the `Conversation` — see [the activity contract](../contracts.md#the-activity-contract). |
| `API-7` | A fact the runtime cannot determine MUST be omitted, never reported as zero. |
| `API-8` | A tool's input or output MUST NOT be reported. |
| `API-9` | Neither array is reported when the run made neither a model call nor a tool call. |

## POST /work/renew

The input-consumer extends its claim while a run goes on.

`POST $CONTROL_URL/work/renew` with `{"convo", "runId", "consumer"}`

| Status | Body |
|---|---|
| `200` | `{"leaseMs": <n>}` — the claim lasts that long from now. |
| `400` | `{"error": "<message>"}` — malformed JSON or a missing field. |
| `404` | `{"error": "<message>"}` — `convo` names no `Conversation`. |
| `409` | `{"error": "<message>", "reason": "lease-lost" \| "wrong-run" \| "wrong-consumer"}` — the claim is gone. The consumer cancels the run, reports nothing and claims again. |

| ID | Requirement |
|---|---|
| `API-13` | The input-consumer MUST renew at least once per third of `leaseMs` for as long as a run lives. |
| `API-14` | A renewal answered `409`, or a full lease of renewals that cannot reach the manager, MUST end the run and report nothing for it. |

## POST /work/failed

The input-consumer reports a run that did not finish: it timed out, the
harness failed or vanished, or the run could not start.

`POST $CONTROL_URL/work/failed` with `{"convo", "runId", "consumer", "reason", "detail"}`

| Status | Body |
|---|---|
| `200` | `{}` — the attempt is recorded and the input waits to be tried again. |
| `400` | `{"error": "<message>"}` — malformed JSON, a missing field, or a `reason` that is not a lower-case word. |
| `404` | `{"error": "<message>"}` — `convo` names no `Conversation`. |
| `409` | `{"error": "<message>", "reason": "lease-lost" \| "wrong-run" \| "wrong-consumer"}` — the claim is not held. |

An input is tried at most five times. Each failed attempt is recorded on
the conversation as a failed run with its number. After the fifth, the
manager dead-letters the input, records a final failed run and tells the
person.

The conversation stays open. The manager picks the delay before a retry,
so the consumer sends none.

| ID | Requirement |
|---|---|
| `API-15` | A run past `RUN_TIMEOUT_MS` MUST be cancelled and then reported failed with the reason `timeout`. |
| `API-16` | A harness that cannot be reached over loopback MUST be reported failed with the reason `harness-exited`. |

## Run API

The harness serves this API on `RUN_API_ADDR` (default `127.0.0.1:8090`), on
loopback only. The `runtime-host` library (`runtimes/host/node`,
`runtimes/host/go`) implements it once per language, and a harness supplies
only `execute(unit, signal)`.

| Endpoint | Answers |
|---|---|
| `POST /run` with `{"runId", "unit"}` | `202` with `Location` and `Retry-After`. `409` when another run is live. `503` before `/ready`. `400` on a bad body. A repeat of the live or last `runId` reattaches and starts nothing. |
| `GET /run/{id}` | `200` with `{"state", "report", "reason", "detail"}`, where `state` is `running`, `completed` or `failed`. `404` for an unknown id. The latest terminal state is kept. |
| `POST /run/{id}/cancel` | `202`. `404` for an unknown id. |
| `GET /ready` | `200` once the harness can take a run. |
| `POST /shutdown` | `202`, then the process exits `0`. |

A `completed` run carries the same `report` body that is posted to
`POST /work/done`, without `convo` or `consumer`. A failed run names a
`reason`: `cancelled` or `harness-error`, the latter with a `detail`.

| ID | Requirement |
|---|---|
| `RUN-1` | A harness MUST serve the five endpoints above on loopback and nowhere else. |
| `RUN-2` | `POST /run` MUST be idempotent by `runId`. A different `runId` while one is live answers `409`. |
| `RUN-3` | `POST /run/{id}/cancel` MUST stop the run. A harness that has not stopped within the shared settle window (default 5000 ms) MUST exit the process, and the claim is released when the pod ends. |
| `RUN-4` | The report MUST be trimmed to the [bounds](#bounds) once, by the library, and never refused. |
| `RUN-5` | `POST /shutdown` MUST stop the harness and exit the process with `0`. |
| `RUN-6` | A harness MUST NOT poll the manager, renew a claim, time a run out or exit on idle. |

### Delivering the report

A definitive rejection means the manager refused the report's content, and
resending the same bytes cannot change the verdict. Retrying it only blocks
the consumer's loop.

| Response | Runtime behaviour |
|---|---|
| transport error, timeout, `408`, `429`, any `5xx` | bounded retry, then log the loss and claim the next input |
| any other `4xx` | NO retry — log the status and body, claim the next input |
| `2xx` | done |

| ID | Requirement |
|---|---|
| `API-10` | A definitive rejection — any `4xx` other than `408`/`429` — MUST NOT be retried by the input-consumer. |
| `API-11` | A transport error, timeout, `408`, `429`, or any `5xx` MUST get a bounded retry before the input-consumer gives up and claims the next input. |
| `API-12` | Every undelivered report MUST leave a log line carrying the response status and body. A report MUST NEVER be dropped silently. |

## Lifecycle

| State | Entered | Left by |
|---|---|---|
| Starting | the manager creates the pod | reaching `Running`, or the start deadline (`MGR-3`) |
| Waiting | `Running`, no inflight run | the input-consumer's `GET /work` returns `200`, or the idle TTL elapses |
| Working | `GET /work` returned a unit and the harness accepted `POST /run` | the report is accepted, the run is cancelled, or the claim is lost |
| Idle | the report is accepted, nothing queued | the next `GET /work` returns a unit, or `RUNTIME_IDLE_TTL_M` elapses |
| Exited | the input-consumer calls `POST /shutdown` then exits `0`, or `/exit` deletes the pod | — |

The pod's `restartPolicy` is `OnFailure`. A container that exits non-zero restarts in
place and the input-consumer reattaches to its held run. Exit `0` is final. A
pod whose harness or input-consumer keeps crashing is reaped, and the next pod
resumes the context.

| ID | Requirement |
|---|---|
| `LC-1` | One inflight unit per conversation. The manager MUST give a consumer asking while another claim is held nothing. |
| `LC-2` | The pod MUST end on exactly one LIFECYCLE condition: no claim for `RUNTIME_IDLE_TTL_M` minutes. The input-consumer abandons its pending `GET /work`, calls `POST /shutdown` on the harness and exits `0`. A harness MUST NOT exit on idle by itself. |
| `LC-3` | `/exit` deletes the pod. Refused while a run is in progress. |
| `LC-4` | Missing or unusable required configuration, detected before the harness answers `/ready`, MUST end the process with a nonzero exit naming what is missing. That is a CRASH the kubelet surfaces and restarts, not a lifecycle exit, and it does not breach `LC-2`'s one-exit rule. |
| `LC-5` | Honouring the pod's own termination signal is likewise not a lifecycle exit. |

## Runtime's obligations

| ID | Requirement |
|---|---|
| `RT-4` | A runtime MUST NOT clone a repository, MUST NOT read a git credential and MUST NOT expect `REPO_URL`, `REPO_REF` or any `GIT_*` variable. It starts in `START_DIR` when set, otherwise in `WORKSPACE`. |
| `RT-5` | When the unit carries `repoContext: omit`, load none of the repository context into the run. Absent or `load` behaves as before. Repository context is the checkout's `CLAUDE.md` and `AGENTS.md`, its rules, skills, commands, hooks and settings, and every agent definition other than the one `agent` or `agentFile` names. That definition, `systemPrompt` and `allowedTools` are not repository context and still apply. |
| `RT-5.1` | A runtime that cannot guarantee `omit` MUST fail the run with a reason naming `repoContext`. It MUST NOT load the context silently. A runtime that never loads repository context at all conforms by construction. |
| `RT-2` | Execute the unit `POST /run` hands over, streaming progress to **stdout**, never a transport of its own. |
| `RT-3` | Compose the tool allowlist as `toolsMode` directs — see [Composing the allowlist](#composing-the-allowlist). |

### Composing the allowlist

| `toolsMode` | Result |
|---|---|
| `merge` | the union, the agent's own tools keeping position |
| `overwrite` | `allowedTools` alone |

| ID | Requirement |
|---|---|
| `RT-3.1` | A runtime that cannot see a repository MUST use `allowedTools` as-is — what `merge` degrades to. |
| `RT-3.2` | An empty allowlist MUST stay empty. No tool substitutes for one nobody declared. |
| `RT-3.3` | An absent or unreadable agent definition MUST contribute nothing, whatever a vendor default would be. |
| `RT-3.4` | Definition path is runtime-specific: `runtimes/claude`/`runtimes/claude-cli`/`runtimes/ollama`/`runtimes/pi` read `.claude/agents/<agent>.md`, `runtimes/copilot` reads `.github/agents/<agent>.agent.md`. |

How the composed allowlist is enforced is the runtime's choice. Passing it to
the vendor as a flag satisfies `RT-3`, and so does a per-invocation decision —
a callback answering each governed call against the composed list.

A per-invocation decision conforms only while the callback is reached for
every governed call, built-ins and MCP tools alike, and denies by default.

### Optional capabilities

| Capability | A runtime may | Trigger |
|---|---|---|
| Context continuity | mint and report `runtimeContextId`, resume one it is given | continuity possible for the deployment |
| `contextSync` | keep live context on pod-local storage, delegate checkpoints to the sidecar | `AgentRuntime.spec.contextSync` |
| aops MCP server | reach coordination verbs behind `AOPS_MCP_TOKEN` | the conversation's wiring binds the `aops` MCP toolset and a coordinator resolves |

A runtime implementing none of these stays fully conformant — see
[Compatibility](#compatibility).

### Security posture

| ID | Requirement |
|---|---|
| `SEC-1` | The manager MUST NOT read a secret. Every credential compiles to `valueFrom`/`envFrom`. |
| `SEC-2` | `AOPS_MCP_TOKEN` MUST be derived, never stored. |
| `SEC-3` | The operator MUST grant the runtime no Kubernetes permissions of its own. `spec.serviceAccountName` is a reference only. |

## Manager's provisions

| ID | Requirement |
|---|---|
| `MGR-1` | One pod per conversation. The manager creates it and owns its lifecycle. |
| `MGR-2` | Context MUST be checkpointed before `POST /work/done` reaches the manager — a handle MUST NOT be recorded before its context is persisted. |
| `MGR-3` | A pod that never reaches `Running` MUST be reaped at a deadline, freeing its admission slot. |
| `MGR-4` | The manager MUST supply every variable in [Environment](#environment). |
| `MGR-6` | `/workspace` MUST hold the resolved repositories, cloned by an init container before the runtime starts, with no git credential in the agent container. |
| `MGR-7` | Once a conversation has a `runtimeContextId`, the manager MUST send it on EVERY unit of that conversation, whatever the input's type — a reply, a task (a Coordinator member's result is one), a job, or a signal's alert or recurrence. It sends none only where continuity is impossible for the deployment, or before the conversation's first run has reported one. |

## Environment

| Container | Kind | Variable | Meaning |
|---|---|---|---|
| both | always | `ROLE` | This container's role in the manager's process topology: `harness` or `input-consumer`. |
| both | always | `RUN_API_ADDR` | The harness's loopback address, default `127.0.0.1:8090`. |
| harness | always | `WORKSPACE` | The populated workspace, `/workspace` — see [Filesystem](#filesystem). |
| harness | always | `HOME` | The live context mount — see [Filesystem](#filesystem). |
| harness | always | `MCP_CONFIG` | Path to the composed MCP configuration. |
| harness | conditional | `START_DIR` | Set when the conversation's `workingDir` resolves — the directory to start in. Otherwise the harness starts in `WORKSPACE`. |
| harness | conditional | `AOPS_MCP_TOKEN` | Set when the conversation's wiring binds the `aops` MCP toolset and a coordinator resolves. |
| input-consumer | always | `CONTROL_URL` | The manager, or a `contextSync` sidecar on loopback. |
| input-consumer | always | `CONVO_ID` | The `Conversation` this pod serves. |
| input-consumer | always | `POD_NAME` | This pod's own name, sent as `consumer`. |
| input-consumer | always | `RUN_TIMEOUT_MS` | One run's ceiling, default 3600000 (`API-15`). |
| input-consumer | always | `RUNTIME_IDLE_TTL_M` | Minutes without a claim before the pod ends (`LC-2`). |

A harness reads none of `CONTROL_URL`, `CONVO_ID`, `POD_NAME`, `RUN_TIMEOUT_MS` or
`RUNTIME_IDLE_TTL_M`. The input-consumer receives none of the harness's
provider credentials.

`CONVO_ID` carries the conversation's system identity (its `ID`), never its
display name — a runtime holds it opaque either way.

`REPO_URL`, `REPO_REF`, `GIT_AUTH_TYPE`, `GIT_SSH_KEY` and `GIT_TOKEN` are
retired from this contract: the runtime receives a populated `/workspace`.

## Filesystem

| Path | Is |
|---|---|
| `/workspace` | The workspace, the value of `WORKSPACE`: the resolved repositories, cloned by an init container before the runtime starts. |
| `$HOME` | The live context mount. |
| the path `MCP_CONFIG` names | The composed MCP configuration (`mcp.json`), read-only. |

## Enums

| Enum | Values | Reading |
|---|---|---|
| `status` | `succeeded`, `failed` | Any other value is read as `failed`. |
| `continuity` | `continued`, `new`, `unavailable` | Absent means no claim, not a lost context. |
| `toolsMode` | `merge`, `overwrite` | Absent or unrecognized reads as `merge`. |

## Bounds

| Bound | Value |
|---|---|
| entries in `turns[]` | ≤ 200 |
| entries in `toolCalls[]` | ≤ 200 |
| any string field of a turn or a tool call | ≤ 200 bytes |
| any integer field of a turn or a tool call | ≥ 0 |
| `result` | truncated to 2000 bytes, never refused |
| `brief` | truncated to 512 bytes, never refused |

## Compatibility

| ID | Requirement |
|---|---|
| `COMPAT-1` | A runtime MUST ignore work-unit fields it does not know. |
| `COMPAT-2` | The manager MUST ignore report fields it does not know. |
| `COMPAT-3` | A published section anchor on this page is a stable name. Renaming one is MAJOR. |

| Version part | Moves when |
|---|---|
| MAJOR | a runtime conformant with the previous version stops conforming |
| MINOR | a new optional capability or field is added |
| PATCH | a clarification that changes no obligation |

`GET /work` answers `400` naming 6.0.0 to a caller that sends no `consumer`. It reserves a future `?version=` query parameter. None is
implemented — an absent parameter means "the version this document
describes," and adding it would be MINOR, not MAJOR.

## Conformance

A runtime implementing every requirement on this page except
[Optional capabilities](#optional-capabilities) is fully conformant — no
optional capability is required, see [Compatibility](#compatibility). A
conformance claim is this checklist walked item by item, each with its own
verdict, never an impression of the whole:

1. The input-consumer long-polls `GET /work` naming its `consumer`, and a harness never calls it. `204` is not an error (`API-1`).
2. A work unit carries exactly one of `promptFile`/`promptText` (`API-2`).
3. Where continuity is possible, context named by `runtimeContextId` is restored before the harness reports ready (`API-3`).
4. A unit carrying `runtimeContextId` runs in that context whatever its framing — reply, task, job, or a signal's alert or recurrence — and the model sees the conversation's earlier turns (`API-3.1`).
5. `turns[]`/`toolCalls[]` are trimmed to the [bounds](#bounds) before they are posted, by the library (`API-4`).
6. `runtimeContextId`/`brief` are LATEST-WINS — absent leaves the stored value untouched (`API-5`).
7. `turns[]`/`toolCalls[]` become one activity hop each, never written to the `Conversation` (`API-6`).
8. A fact the runtime cannot determine is omitted, never reported as zero (`API-7`).
9. A tool's input or output is never reported (`API-8`).
10. Neither array is reported when the run made neither a model call nor a tool call (`API-9`).
11. The input-consumer never retries a definitive `4xx` (not `408`/`429`) from `POST /work/done` (`API-10`).
12. A transport error, timeout, `408`, `429`, or any `5xx` gets a bounded retry before giving up (`API-11`).
13. Every undelivered report leaves a log line carrying the response status and body — never dropped silently (`API-12`).
14. One inflight unit per conversation — a claim asked for while another is held gets nothing back (`LC-1`).
15. The pod ends on exactly one LIFECYCLE condition: no claim for `RUNTIME_IDLE_TTL_M` minutes, by `POST /shutdown` and exit `0` from the input-consumer (`LC-2`).
16. `/exit` deletes the pod, refused while a run is in progress (`LC-3`).
17. Missing or unusable required configuration before the harness reports ready ends the process with a nonzero exit naming the gap — a crash, not a lifecycle exit (`LC-4`).
18. Honouring the pod's own termination signal is likewise not a lifecycle exit (`LC-5`).
19. Never clones a repository, reads a git credential or expects `REPO_URL`, `REPO_REF` or a `GIT_*` variable, and starts in `START_DIR` or `WORKSPACE` (`RT-4`).
20. Executes the unit `POST /run` hands over, streaming progress to stdout, never a transport of its own (`RT-2`).
21. Composes the tool allowlist as `toolsMode` directs (`RT-3`).
22. A runtime that cannot see a repository uses `allowedTools` as-is (`RT-3.1`).
23. An empty allowlist stays empty — no tool substitutes for one nobody declared (`RT-3.2`).
24. An absent or unreadable agent definition contributes nothing (`RT-3.3`).
25. The definition path is runtime-specific, per vendor (`RT-3.4`).
26. The manager never reads a secret — every credential compiles to `valueFrom`/`envFrom` (`SEC-1`).
27. `AOPS_MCP_TOKEN` is derived, never stored (`SEC-2`).
28. The operator grants the runtime no Kubernetes permissions of its own (`SEC-3`).
29. One pod per conversation, created and owned by the manager (`MGR-1`).
30. Context is checkpointed before `POST /work/done` reaches the manager (`MGR-2`).
31. A pod that never reaches `Running` is reaped at a deadline (`MGR-3`).
32. The manager supplies every variable in [Environment](#environment) (`MGR-4`).
33. `/workspace` holds the resolved repositories before the runtime starts, with no git credential in the agent container (`MGR-6`).
34. Once a conversation has a `runtimeContextId`, the manager sends it on every unit of that conversation, whatever the input's type (`MGR-7`).
35. A runtime ignores work-unit fields it does not know (`COMPAT-1`).
36. The manager ignores report fields it does not know (`COMPAT-2`).
37. A published section anchor is a stable name — renaming one is MAJOR (`COMPAT-3`).
38. A unit carrying `repoContext: omit` loads none of the repository context, and the agent definition, `systemPrompt` and `allowedTools` still apply (`RT-5`).
39. A runtime that cannot guarantee `omit` fails the run naming `repoContext` instead of loading the context silently (`RT-5.1`).
40. The input-consumer renews at least once per third of `leaseMs` while a run lives (`API-13`).
41. A renewal answered `409`, or a full lease of failed renewals, ends the run and reports nothing for it (`API-14`).
42. A run past `RUN_TIMEOUT_MS` is cancelled and reported failed with the reason `timeout` (`API-15`).
43. An unreachable harness is reported failed with the reason `harness-exited` (`API-16`).
44. The harness serves the five run API endpoints on loopback only (`RUN-1`).
45. `POST /run` is idempotent by `runId`, and a different live run answers `409` (`RUN-2`).
46. A cancel stops the run, and a harness that has not stopped within the settle window exits the process (`RUN-3`).
47. The report is trimmed once, by the library, and never refused (`RUN-4`).
48. `POST /shutdown` stops the harness and exits `0` (`RUN-5`).
49. A harness never polls, renews, times a run out or exits on idle (`RUN-6`).

A runtime built on `runtimes/host/node` or `runtimes/host/go` passes items 44 to 48 by construction. The black-box suite `platform/manager/test/conformance/runapi_test.go` runs the same checks against both libraries.

## Changelog

| Version | Date | Changed |
|---|---|---|
| 6.0.0 | 2026-12-18 | BREAKING: the runtime no longer polls, times a run out, posts its own report or exits on idle. The pod gains an `input-consumer` container that does all four, and the runtime container, now the `harness`, serves the [run API](#run-api) on loopback. Added `API-13` to `API-16` and `RUN-1` to `RUN-6`, and the endpoints `POST /work/renew` and `POST /work/failed`. `GET /work` requires `consumer` and returns `leaseMs`. `POST /work/done` answers `409` for a claim not held and takes an optional `consumer`. `CONTROL_URL`, `CONVO_ID`, `POD_NAME` and `RUNTIME_IDLE_TTL_M` leave the harness, and `RUN_TIMEOUT_MS` and `RUN_API_ADDR` are new. The container `worker` is renamed `harness`. A runtime that polled itself was conformant with 5.1.0 and stops conforming here, per this page's own Compatibility rule. |
| 5.1.0 | 2026-12-15 | Added `RT-5` and `RT-5.1` and the `repoContext` work-unit field (`member-shared-workspace`): a unit may ask the runtime to load none of the checkout's repository context. A runtime ignoring the unknown field keeps working, so this is MINOR. Every shipped runtime conforms. |
| 5.0.0 | 2026-12-11 | BREAKING: a conversation's runtime sees its own context on EVERY unit. Added `API-3.1` (a unit carrying `runtimeContextId` runs in that context whatever its framing, and the model sees the earlier turns) and `MGR-7` (the manager sends the handle on every unit once one exists, not only on a reply). The manager used to send it on replies alone, so a Coordinator member's result — a task — ran in a fresh context and its report replaced the conversation's real handle; a runtime that kept a live session in the pod hid this, one that opens a session per unit did not. A runtime that resumed only a reply-framed unit was conformant with 4.0.0 and stops conforming here, per this page's own Compatibility rule. |
| 4.0.0 | 2026-12-06 | BREAKING: the runtime no longer clones a repository (`multi-repo-workspace`). Retired `RT-1` and `MGR-5`, and the variables `REPO_URL`, `REPO_REF`, `GIT_AUTH_TYPE`, `GIT_SSH_KEY` and `GIT_TOKEN`, and added `RT-4`, `MGR-6`, `WORKSPACE` and `START_DIR`, and changed the work unit's `agentFile` to the resolved agent file's absolute path under `/workspace`. The checkout moved from `/data/workspace` to `/workspace`, populated by an init container. |
| 3.0.0 | 2026-11-22 | BREAKING: `CONVO_ID` now carries the conversation's system identity (its `ID`), never its display name (`conversation-identity`), so the value's meaning changed. The "always present" row is unchanged and a runtime holding the value opaque keeps working, but one that parsed it as the name stops conforming. |
| 2.0.2 | 2026-11-17 | Named `runtimes/claude-cli` and `runtimes/pi` among the runtimes reading `.claude/agents/<agent>.md` (`RT-3.4`). Clarifies an obligation, changes none. |
| 2.0.1 | 2026-10-25 | Clarified `RT-3` (Composing the allowlist): a per-invocation decision satisfies it as well as passing a flag, provided the callback is reached for every governed call and denies by default. Clarifies an obligation, changes none. |
| 2.0.0 | 2026-10-22 | Added the startup-configuration-failure crash ruling (`LC-4`, `LC-5`) — missing or unusable required config before the first poll is a nonzero crash, not a lifecycle exit. Added the `/work/done` definitive-rejection table (`API-10`, `API-11`, `API-12`) — a definitive `4xx` is never retried, a transient failure keeps its bounded retry, and every undelivered report is logged. The work-unit and completion-report tables are now GENERATED from the manager's own Go structs, and [Conformance](#conformance) is now a numbered checklist reaching every requirement on this page. BREAKING: `API-10`/`11`/`12` constrain a `/work/done` 4xx response that 1.0.0 left unconstrained — a runtime that retried a definitive rejection forever was conformant with 1.0.0 and stops conforming here, per this page's own Compatibility rule. |
| 1.0.0 | 2026-10-17 | Initial release. |
