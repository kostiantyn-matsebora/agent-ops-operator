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

**Version 5.2.0**

This specification gives everything necessary to build and maintain an
`AgentRuntime` — a harness agent-ops does not ship.

## Conventions

MUST / MUST NOT / SHOULD / MAY follow RFC 2119. Every requirement carries
a stable ID, prefixed by the section it belongs to:

| Prefix | Section |
|---|---|
| `API-n` | `GET /work` / `POST /work/done` / `POST /work/trace` |
| `LC-n` | [Lifecycle](#lifecycle) |
| `RT-n` | [Runtime's obligations](#runtimes-obligations) |
| `MGR-n` | [Manager's provisions](#managers-provisions) |
| `SEC-n` | [Security posture](#security-posture) |
| `COMPAT-n` | [Compatibility](#compatibility) |

## GET /work

Long-polls for this conversation's next work unit.

The manager answers with the conversation's next input as soon as one is waiting. It answers with nothing while a unit is still inflight.

`GET $CONTROL_URL/work?convo=$CONVO_ID&pod=$POD_NAME&wait=25`

| Param | Required | Meaning |
|---|---|---|
| `convo` | yes | The `Conversation` to poll for. |
| `pod` | no | This pod's own name, logged by the manager. |
| `wait` | no | Seconds to block. Clamped to 30 server-side — a runtime asking for more still gets at most 30. |

| Status | Body |
|---|---|
| `400` | `{"error": "missing convo"}` — `convo` was empty. |
| `204` | No work yet. Not an error. |
| `200` | A work unit, below. |

**Example — `200`:**

```json
{"runId": "r-7f2a", "convo": "convo-abc12", "agent": "release-notes",
 "allowedTools": "Bash,Read", "toolsMode": "merge", "maxTurns": 40}
```

### Work unit

<!-- generated: struct-table file=platform/manager/internal/conversations/handler/dispatch/dispatch.go struct=WorkUnit -->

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
| `API-1` | A runtime MUST long-poll this endpoint while able to accept work. `204` is not an error. |
| `API-2` | Exactly one of `promptFile`/`promptText` is set. |
| `API-3` | Where continuity is possible for the deployment, context named by `runtimeContextId` MUST already be restored before this call answers. |
| `API-3.1` | A unit carrying `runtimeContextId` MUST run in the context that handle names, whatever the unit's framing — a reply, a task (a Coordinator member's result is one), a job, or a signal's alert or recurrence. The model MUST see the conversation's earlier turns, and the runtime MUST NOT answer from a fresh context or report a different handle for the unit. A context that cannot be reached is reported as `continuity: unavailable`, never replaced silently. |

## POST /work/done

Reports a run's outcome and closes out the inflight unit.

The manager closes out the inflight unit, so the next waiting input becomes available to `GET /work`.

`POST $CONTROL_URL/work/done`

| Status | Body |
|---|---|
| `200` | `{"ok": true}` |
| `400` | `{"error": "<message>"}` — malformed JSON, or a [bound](#bounds) exceeded (message names the field and the bound broken). Whole report refused, never trimmed. |
| `404` | `{"error": "<message>"}` — `convo` names no `Conversation`. |
| `500` | `{"error": "<message>"}` — transient, not a runtime fault. Retrying the same report is not refused. |

**Example — request:**

```json
{"convo": "convo-abc12", "runId": "r-7f2a", "status": "succeeded",
 "runtimeContextId": "ctx-91c3", "continuity": "continued",
 "result": "Opened PR #482.", "brief": "Drafted the v2 release notes."}
```

### Completion report

<!-- generated: struct-table file=platform/manager/internal/conversations/contract/work.go struct=WorkDone -->

| Field | Type | Required | Description |
|---|---|---|---|
| `convo` | `string` | **yes** | The Conversation this report is for. |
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

<!-- generated: struct-table file=platform/manager/internal/conversations/contract/work.go struct=Turn -->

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

<!-- generated: struct-table file=platform/manager/internal/conversations/contract/work.go struct=ToolCall -->

| Field | Type | Required | Description |
|---|---|---|---|
| `tool` | `string` | **yes** | The tool's name in the agent-ops vocabulary: `Bash`, `Read`, or `mcp__<server>__<tool>`. |
| `server` | `string` |  | The MCP server the call reached. |
| `durationMs` | `integer` |  | The wall time from the call to its result. |
| `resultBytes` | `integer` |  | The size of the result the tool returned. |

<!-- /generated -->

| ID | Requirement |
|---|---|
| `API-4` | `turns[]`/`toolCalls[]` MUST be trimmed to the [bounds](#bounds) before posting. |
| `API-5` | `runtimeContextId`/`brief` are LATEST-WINS. Absent leaves the stored value untouched. |
| `API-6` | `turns[]`/`toolCalls[]` become one activity hop each (`model.call`/`tool.call`), never written to the `Conversation` — see [the activity contract](../contracts.md#the-activity-contract). |
| `API-7` | A fact the runtime cannot determine MUST be omitted, never reported as zero. |
| `API-8` | A tool's input or output MUST NOT be reported in the completion report's `toolCalls[]`. The trace ([Optional capabilities](#optional-capabilities)) is the one place either MAY travel. |
| `API-9` | Neither array is reported when the run made neither a model call nor a tool call. |

### Delivering the report

A definitive rejection means the manager refused the report's content, and
resending the same bytes cannot change the verdict. Retrying it only blocks
the poll loop.

| Response | Runtime behaviour |
|---|---|
| transport error, timeout, `408`, `429`, any `5xx` | bounded retry, then log the loss and resume polling |
| any other `4xx` | NO retry — log the status and body, resume polling |
| `2xx` | done |

| ID | Requirement |
|---|---|
| `API-10` | A definitive rejection — any `4xx` other than `408`/`429` — MUST NOT be retried. |
| `API-11` | A transport error, timeout, `408`, `429`, or any `5xx` MUST get a bounded retry before the runtime gives up and resumes polling. |
| `API-12` | Every undelivered report MUST leave a log line carrying the response status and body. A report MUST NEVER be dropped silently. |

## POST /work/trace

Posts a batch of trace events for the conversation's current inflight run —
the runtime's OPTIONAL live account of what the run is doing. See
[Optional capabilities](#optional-capabilities).

`POST $CONTROL_URL/work/trace`

| Status | Body |
|---|---|
| `200` | `{"ok": true}` — accepted. Also the answer, with nothing stored, for a batch naming a run that is no longer this conversation's inflight run. |
| `400` | `{"error": "<message>"}` — malformed JSON, an event missing `convo`/`runId`/`seq`/`kind` (message names the missing field), or a [bound](#bounds) exceeded (message names the field and the bound broken). Whole batch refused, never trimmed. |
| `404` | `{"error": "<message>"}` — `convo` names no `Conversation`. |

**Example — request:**

```json
{"events": [
  {"convo": "convo-abc12", "runId": "r-7f2a", "seq": 1, "kind": "thinking",
   "text": "Checking the open pull requests…"},
  {"convo": "convo-abc12", "runId": "r-7f2a", "seq": 2, "kind": "tool.start",
   "toolCallId": "call-1", "tool": "Bash", "arguments": "gh pr list"},
  {"convo": "convo-abc12", "runId": "r-7f2a", "seq": 3, "kind": "tool.end",
   "toolCallId": "call-1", "success": true, "output": "#482 open\n"}
]}
```

### Trace batch

<!-- generated: struct-table file=platform/manager/internal/conversations/contract/work.go struct=TraceBatch -->

| Field | Type | Required | Description |
|---|---|---|---|
| `events` | `[]TraceEvent` | **yes** | One or more trace events, flushed together. |

<!-- /generated -->

### Trace event

<!-- generated: struct-table file=platform/manager/internal/conversations/contract/work.go struct=TraceEvent -->

| Field | Type | Required | Description |
|---|---|---|---|
| `convo` | `string` | **yes** | The Conversation this event belongs to, by its ID — the same identity /work/done resolves by, never the display Name. |
| `runId` | `string` | **yes** | The run this event belongs to, the id the work unit carried. |
| `seq` | `integer` | **yes** | A sequence number, unique and increasing within the run. |
| `kind` | `string` | **yes** | One of thinking/text/tool.start/tool.update/tool.end — see the TraceKind* constants. |
| `text` | `string` |  | The thinking or text content, on a thinking or text event. |
| `toolCallId` | `string` |  | The tool call this event belongs to, so parallel tool calls stay paired. |
| `tool` | `string` |  | The tool's name, on tool.start. |
| `arguments` | `string` |  | The tool's arguments, on tool.start, bounded to MaxTraceArgumentsBytes. |
| `output` | `string` |  | The tool's output, on tool.end, bounded to MaxTraceOutputBytes. |
| `success` | `boolean` |  | Whether the tool call succeeded, on tool.end. |
| `truncated` | `boolean` |  | Set when the RUNTIME cut Arguments or Output on this event to its own bound before sending. |

<!-- /generated -->

| ID | Requirement |
|---|---|
| `API-13` | Each event MUST carry `convo`, `runId`, `seq` and `kind`. A batch violating this MUST be refused with `400` naming the missing field. Malformed JSON MUST be refused with `400` too, with no field to name. |
| `API-14` | `arguments`, `output` and the whole batch MUST be bounded to [Bounds](#bounds), with cut content marked `truncated`. A batch still exceeding a bound MUST be refused with `400`, never trimmed by the manager. |
| `API-15` | Events naming a run that is not the conversation's current inflight run MUST be discarded — not persisted, not forwarded to a subscriber, and not treated as an error. |

## Lifecycle

| State | Entered | Left by |
|---|---|---|
| Starting | the manager creates the pod | reaching `Running`, or the start deadline (`MGR-3`) |
| Polling | `Running`, no inflight run | `GET /work` returns `200`, or the idle TTL elapses |
| Working | `GET /work` returned a unit | `POST /work/done` is accepted |
| Idle | `POST /work/done` is accepted, nothing queued | the next `GET /work` returns a unit, or `RUNTIME_IDLE_TTL_M` elapses |
| Exited | `exit 0` from Idle, or `/exit` deletes the pod | — |

| ID | Requirement |
|---|---|
| `LC-1` | One inflight unit per conversation, in order. The manager enforces it, so a runtime polling while Working MUST get nothing back. |
| `LC-2` | A runtime MUST exit on exactly one LIFECYCLE condition: no work for `RUNTIME_IDLE_TTL_M` minutes. |
| `LC-3` | `/exit` deletes the pod. Refused while a run is in progress. |
| `LC-4` | Missing or unusable required configuration, detected before the first `GET /work` poll, MUST end the process with a nonzero exit naming what is missing. That is a CRASH the kubelet surfaces and restarts, not a lifecycle exit, and it does not breach `LC-2`'s one-exit rule. |
| `LC-5` | Honouring the pod's own termination signal is likewise not a lifecycle exit. |

## Runtime's obligations

| ID | Requirement |
|---|---|
| `RT-4` | A runtime MUST NOT clone a repository, MUST NOT read a git credential and MUST NOT expect `REPO_URL`, `REPO_REF` or any `GIT_*` variable. It starts in `START_DIR` when set, otherwise in `WORKSPACE`. |
| `RT-5` | When the unit carries `repoContext: omit`, load none of the repository context into the run. Absent or `load` behaves as before. Repository context is the checkout's `CLAUDE.md` and `AGENTS.md`, its rules, skills, commands, hooks and settings, and every agent definition other than the one `agent` or `agentFile` names. That definition, `systemPrompt` and `allowedTools` are not repository context and still apply. |
| `RT-5.1` | A runtime that cannot guarantee `omit` MUST fail the run with a reason naming `repoContext`. It MUST NOT load the context silently. A runtime that never loads repository context at all conforms by construction. |
| `RT-2` | Execute the returned unit, streaming progress to **stdout**. Posting a trace batch to [`POST /work/trace`](#post-worktrace) is the one other transport of its own a runtime may use — no other transport of its own, ever. |
| `RT-3` | Compose the tool allowlist as `toolsMode` directs — see [Composing the allowlist](#composing-the-allowlist). |
| `RT-6` | A runtime posting a trace MUST send without waiting on delivery. A failed or refused send MUST NOT fail, delay or retry the run. |
| `RT-6.1` | A `404` response to a trace post MUST end trace sending for that run. The run itself MUST continue and report normally. |
| `RT-7` | A runtime that traces MUST omit any event kind its vendor does not expose, and MUST NOT synthesize one. |
| `RT-8` | Tracing MUST NOT change the model, its thinking configuration, the tool allowlist, the reply, or the run report. |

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
| Run trace | post a live trace to [`POST /work/trace`](#post-worktrace) | the runtime's vendor exposes any of thinking/text/tool events and it chooses to post them |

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

| Kind | Variable | Meaning |
|---|---|---|
| always | `ROLE` | This pod's role in the manager's process topology. |
| always | `CONVO_ID` | The `Conversation` this pod serves. |
| always | `CONTROL_URL` | Where to long-poll and report — the manager, or a `contextSync` sidecar on loopback. |
| always | `WORKSPACE` | The populated workspace, `/workspace` — see [Filesystem](#filesystem). |
| always | `RUNTIME_IDLE_TTL_M` | Minutes without work before exit (LC-2). |
| always | `HOME` | The live context mount — see [Filesystem](#filesystem). |
| always | `MCP_CONFIG` | Path to the composed MCP configuration. |
| always | `POD_NAME` | This pod's own name. |
| conditional | `START_DIR` | Set when the conversation's `workingDir` resolves — the directory to start in. Otherwise the runtime starts in `WORKSPACE`. |
| conditional | `AOPS_MCP_TOKEN` | Set when the conversation's wiring binds the `aops` MCP toolset and a coordinator resolves. |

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
| `kind` (trace event) | `thinking`, `text`, `tool.start`, `tool.update`, `tool.end` | A kind the runtime's vendor does not expose is omitted, never synthesized (`RT-7`). |

## Bounds

| Bound | Value |
|---|---|
| entries in `turns[]` | ≤ 200 |
| entries in `toolCalls[]` | ≤ 200 |
| any string field of a turn or a tool call | ≤ 200 bytes |
| any integer field of a turn or a tool call | ≥ 0 |
| `result` | truncated to 2000 bytes, never refused |
| `brief` | truncated to 512 bytes, never refused |
| trace flush interval | 100 ms, a starting point pending measurement |
| one trace batch | ≤ 256 KiB, a starting point pending measurement |
| one tool call's `arguments` in a trace event | ≤ 8 KiB, a starting point pending measurement |
| one tool call's `output` in a trace event | ≤ 32 KiB, a starting point pending measurement |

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

`GET /work` reserves a future `?version=` query parameter. None is
implemented — an absent parameter means "the version this document
describes," and adding it would be MINOR, not MAJOR.

## Conformance

A runtime implementing every requirement on this page except
[Optional capabilities](#optional-capabilities) is fully conformant — no
optional capability is required, see [Compatibility](#compatibility). A
conformance claim is this checklist walked item by item, each with its own
verdict, never an impression of the whole:

1. Long-polls `GET /work` while able to accept work. `204` is not an error (`API-1`).
2. A work unit carries exactly one of `promptFile`/`promptText` (`API-2`).
3. Where continuity is possible, context named by `runtimeContextId` is restored before `GET /work` answers (`API-3`).
4. A unit carrying `runtimeContextId` runs in that context whatever its framing — reply, task, job, or a signal's alert or recurrence — and the model sees the conversation's earlier turns (`API-3.1`).
5. `turns[]`/`toolCalls[]` are trimmed to the [bounds](#bounds) before posting (`API-4`).
6. `runtimeContextId`/`brief` are LATEST-WINS — absent leaves the stored value untouched (`API-5`).
7. `turns[]`/`toolCalls[]` become one activity hop each, never written to the `Conversation` (`API-6`).
8. A fact the runtime cannot determine is omitted, never reported as zero (`API-7`).
9. A tool's input or output is never reported in the completion report's `toolCalls[]` (`API-8`).
10. Neither array is reported when the run made neither a model call nor a tool call (`API-9`).
11. A definitive `4xx` (not `408`/`429`) from `POST /work/done` is never retried (`API-10`).
12. A transport error, timeout, `408`, `429`, or any `5xx` gets a bounded retry before giving up (`API-11`).
13. Every undelivered report leaves a log line carrying the response status and body — never dropped silently (`API-12`).
14. One inflight unit per conversation — polling while Working gets nothing back (`LC-1`).
15. The runtime exits on exactly one LIFECYCLE condition: no work for `RUNTIME_IDLE_TTL_M` minutes (`LC-2`).
16. `/exit` deletes the pod, refused while a run is in progress (`LC-3`).
17. Missing or unusable required configuration before the first poll ends the process with a nonzero exit naming the gap — a crash, not a lifecycle exit (`LC-4`).
18. Honouring the pod's own termination signal is likewise not a lifecycle exit (`LC-5`).
19. Never clones a repository, reads a git credential or expects `REPO_URL`, `REPO_REF` or a `GIT_*` variable, and starts in `START_DIR` or `WORKSPACE` (`RT-4`).
20. Executes the returned unit, streaming progress to stdout — a trace batch to `POST /work/trace` is the only other transport of its own it may use (`RT-2`).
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
40. A trace event posted to `POST /work/trace` carries `convo`, `runId`, `seq` and `kind`, refused with `400` naming the missing field otherwise, or malformed JSON refused with `400` too (`API-13`).
41. `arguments`, `output` and the whole batch are bounded, cut content marked `truncated`, and a batch still exceeding a bound is refused with `400` (`API-14`).
42. Events naming a run that is not the conversation's current inflight run are discarded — never persisted, forwarded or treated as an error (`API-15`).
43. A runtime posting a trace sends without waiting on delivery, and a failed or refused send never fails, delays or retries the run (`RT-6`).
44. A `404` response to a trace post ends trace sending for that run, and the run itself keeps going and reports normally (`RT-6.1`).
45. A runtime that traces omits any event kind its vendor does not expose, and never synthesizes one (`RT-7`).
46. Tracing changes none of the model, its thinking configuration, the tool allowlist, the reply, or the run report (`RT-8`).

## Changelog

| Version | Date | Changed |
|---|---|---|
| 5.2.0 | 2026-12-31 | Added `POST /work/trace` — an OPTIONAL capability: a runtime may post a live batch of `thinking`/`text`/`tool.start`/`tool.update`/`tool.end` trace events for its own inflight run, which the manager forwards and never persists (`runtime-trace`). Added `RT-6`, `RT-6.1`, `RT-7` and `RT-8` and the route's own `API-13`, `API-14`, `API-15`. Reworded `RT-2`: posting a trace batch is the one other transport of its own a runtime may use beside stdout. Reworded `API-8`: the ban on reporting a tool's input or output is scoped to the completion report — the trace is the one place either may travel. A runtime emitting no trace is unaffected, so this is MINOR. Every shipped runtime conforms by emitting none until its own task adds tracing. |
| 5.1.1 | 2026-12-25 | Clarified `LC-1` and the `GET /work` and `POST /work/done` prose: the manager, not the runtime, enforces one inflight unit per conversation and in order, answering a poll with the next waiting input once the inflight unit is closed out (`manager-modulith`, approved by the owner with that change). It clarifies an obligation the manager already met and changes none, so this is PATCH. Every shipped runtime conforms: none polls while Working, and none relies on more than one unit being handed out. |
| 5.1.0 | 2026-12-15 | Added `RT-5` and `RT-5.1` and the `repoContext` work-unit field (`member-shared-workspace`): a unit may ask the runtime to load none of the checkout's repository context. A runtime ignoring the unknown field keeps working, so this is MINOR. Every shipped runtime conforms. |
| 5.0.0 | 2026-12-11 | BREAKING: a conversation's runtime sees its own context on EVERY unit. Added `API-3.1` (a unit carrying `runtimeContextId` runs in that context whatever its framing, and the model sees the earlier turns) and `MGR-7` (the manager sends the handle on every unit once one exists, not only on a reply). The manager used to send it on replies alone, so a Coordinator member's result — a task — ran in a fresh context and its report replaced the conversation's real handle. A runtime that kept a live session in the pod hid this, one that opens a session per unit did not. A runtime that resumed only a reply-framed unit was conformant with 4.0.0 and stops conforming here, per this page's own Compatibility rule. |
| 4.0.0 | 2026-12-06 | BREAKING: the runtime no longer clones a repository (`multi-repo-workspace`). Retired `RT-1` and `MGR-5`, and the variables `REPO_URL`, `REPO_REF`, `GIT_AUTH_TYPE`, `GIT_SSH_KEY` and `GIT_TOKEN`, and added `RT-4`, `MGR-6`, `WORKSPACE` and `START_DIR`, and changed the work unit's `agentFile` to the resolved agent file's absolute path under `/workspace`. The checkout moved from `/data/workspace` to `/workspace`, populated by an init container. |
| 3.0.0 | 2026-11-22 | BREAKING: `CONVO_ID` now carries the conversation's system identity (its `ID`), never its display name (`conversation-identity`), so the value's meaning changed. The "always present" row is unchanged and a runtime holding the value opaque keeps working, but one that parsed it as the name stops conforming. |
| 2.0.2 | 2026-11-17 | Named `runtimes/claude-cli` and `runtimes/pi` among the runtimes reading `.claude/agents/<agent>.md` (`RT-3.4`). Clarifies an obligation, changes none. |
| 2.0.1 | 2026-10-25 | Clarified `RT-3` (Composing the allowlist): a per-invocation decision satisfies it as well as passing a flag, provided the callback is reached for every governed call and denies by default. Clarifies an obligation, changes none. |
| 2.0.0 | 2026-10-22 | Added the startup-configuration-failure crash ruling (`LC-4`, `LC-5`) — missing or unusable required config before the first poll is a nonzero crash, not a lifecycle exit. Added the `/work/done` definitive-rejection table (`API-10`, `API-11`, `API-12`) — a definitive `4xx` is never retried, a transient failure keeps its bounded retry, and every undelivered report is logged. The work-unit and completion-report tables are now GENERATED from the manager's own Go structs, and [Conformance](#conformance) is now a numbered checklist reaching every requirement on this page. BREAKING: `API-10`/`11`/`12` constrain a `/work/done` 4xx response that 1.0.0 left unconstrained — a runtime that retried a definitive rejection forever was conformant with 1.0.0 and stops conforming here, per this page's own Compatibility rule. |
| 1.0.0 | 2026-10-17 | Initial release. |
