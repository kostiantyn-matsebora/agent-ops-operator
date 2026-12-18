---
title: "Run agents on your own backend"
permalink: /guides/agent-runtime/
description: >-
  What an agent runtime is, the three parts it is built from, and how to
  implement one for a backend agent-ops does not ship.

next:
  eyebrow: Reference
  title: Every AgentRuntime field
  body: >-
    The kind's own spec page — a commented example and every field, in the
    sidebar's CRDs group.
  url: /agent-ops-operator/crds/agent-runtime/
---

An **agent runtime** is what executes an agent: a container image plus an
`AgentRuntime` resource describing it. The image serves a small loopback
HTTP contract, the run API — ready, execute, report, cancel, shut down.

The pod's `input-consumer` sidecar drives that contract. Polling the
manager, timing a run out and reporting its outcome are the sidecar's
job, never the runtime's.

![The manager hands a work unit to your pod's input-consumer, which starts a run on your runtime over the run API and reports the result back.]({{ '/assets/img/guides/agent-runtime-light.svg' | relative_url }}){: .ao-diagram}

## Before you start

Write a runtime when the backend differs or you need behaviour `runtimes/claude` doesn't implement. Review [the runtime contract]({{ '/contracts/runtime/' | relative_url }}) first.

{: .ao-callout}
> **Your runtime applies the tool allowlist, and nothing checks that it did.**

## The overall shape

1. **A container image** serving the run API — ready, execute, report, cancel, shut down.
2. **An `AgentRuntime` resource** declaring the image, its ServiceAccount, and what continuity it promises.
3. **A `Pipeline` naming it** through `runtimeRef`.

## 1. Serve the run API

Your runtime answers five endpoints on loopback (`RUN_API_ADDR`, default
`127.0.0.1:8090`). The `input-consumer` sidecar calls them — your runtime
calls the manager for nothing.

| Endpoint | Your runtime answers |
|---|---|
| `GET /ready` | `200` once it can take a run |
| `POST /run` with `{"runId", "unit"}` | `202`, the run starts |
| `GET /run/{id}` | `200` with `{"state", "report", ...}` — `running`, then `completed` or `failed` |
| `POST /run/{id}/cancel` | `202`, the run stops |
| `POST /shutdown` | `202`, then your process exits `0` |

`runtimes/host/node` and `runtimes/host/go` implement all five once per
language. You supply only `execute(unit, signal)` — see
[the run API]({{ '/contracts/runtime/' | relative_url }}#run-api) for the
exact shapes and requirements RUN-1 to RUN-6.

{: .ao-callout}
> **Your runtime must not poll, renew a claim, time a run out, or exit on idle.** The input-consumer does all of that.

## 2. Read the workspace

A `workspace-sync` init container clones every repository before your runtime
starts. Your runtime never clones, never reads a git credential, and never
sees `REPO_URL`, `REPO_REF` or any `GIT_*` variable — those are retired from
the contract.

```sh
cd "${START_DIR:-$WORKSPACE}"
```

```powershell
Set-Location ($env:START_DIR ?? $env:WORKSPACE)
```

- `WORKSPACE` is always `/workspace`, populated whether it holds nothing, one
  repository's files directly, or several under `/workspace/<name>/`.
- `START_DIR` is set only when a conversation's `workingDir` resolves, and is
  always a subdirectory of `WORKSPACE` — otherwise start in `WORKSPACE` itself.
- `agentFile`, when the work unit carries one, is an absolute path. Read it
  rather than assuming a conventional location.

## 3. Compose the tool allowlist

`allowedTools` from the work unit plus `tools:` from `.claude/agents/<agent>.md` — see [Composing the allowlist]({{ '/contracts/runtime/' | relative_url }}#composing-the-allowlist).

| `toolsMode` | Pass to the model |
|---|---|
| `merge` | union, definition's entries keep position |
| `overwrite` | `allowedTools` alone |

## 4. Answer `GET /run/{id}` with the outcome

Run the unit `POST /run` delivered. While it runs, `GET /run/{id}` answers
`{"state": "running"}`. Once it ends, answer with the terminal state and
the report:

```json
{"state": "completed", "report": {
  "status": "succeeded", "result": "the answer, as markdown",
  "runtimeContextId": "abc123", "continuity": "continued"
}}
```

- `report` carries the same fields the input-consumer posts to
  `POST /work/done`, minus `convo` and `consumer` — see
  [the completion report]({{ '/contracts/runtime/' | relative_url }}#completion-report).
- `status`: `succeeded`/`failed`. `continuity`: `continued`/`new`/`unavailable`.
- A `failed` state names a `reason` — `cancelled` or `harness-error` with a `detail`.
- `runtimes/host/node`/`runtimes/host/go` trim `turns[]`/`toolCalls[]` to
  [bounds]({{ '/contracts/runtime/' | relative_url }}#bounds) for you (≤200
  entries, ≤200 bytes per string) — you never post this report yourself.

## 5. Exit when idle

Nothing to do. After `RUNTIME_IDLE_TTL_M` minutes with no work, the pod's `input-consumer` calls `POST /shutdown` on your runtime container, then exits and ends the pod.

## 6. Declare the AgentRuntime

```yaml
apiVersion: agentops.dev/v1alpha1
kind: AgentRuntime
metadata:
  name: my-runtime
spec:
  image: registry.example.com/my-runtime:1.0.0
  contextStorage: volume   # volume | external | none
  serviceAccountName: agentops-runtime
  idleTtlMinutes: 10
```

`contextStorage`: `volume` (PVC), `external` (elsewhere), `none` (stateless).

{: .ao-callout}
> **Pod exec grants every Secret in the namespace.**

## 7. Point a Pipeline at it

```sh
kubectl -n agent-ops patch pipeline my-route --type=merge \
  -p '{"spec":{"runtimeRef":{"name":"my-runtime"}}}'
```

```powershell
kubectl -n agent-ops patch pipeline my-route --type=merge `
  -p '{\"spec\":{\"runtimeRef\":{\"name\":\"my-runtime\"}}}'
```

A typo in `runtimeRef` turns `Ready=False`. Existing conversations keep their runtime.

## Verify

- `GET /ready` answers `200` before the input-consumer's first `POST /run`
- Composed allowlist appears in logs before model execution
- `GET /run/{id}` moves from `running` to `completed` (or `failed`) with a report
- `POST /run/{id}/cancel` stops the run within the settle window
- Pipeline shows `Ready=True`
- Conversation logs show the unit, allowlist, and answer

## What comes next

1. [The runtime contract]({{ '/contracts/runtime/' | relative_url }}) — every field, enums, bounds, and the conformance checklist
2. [`runtimes/claude`](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/runtimes/claude/) — the reference implementation (~200 lines)
3. [The CRD reference]({{ '/crds/agent-runtime/' | relative_url }}) — every `AgentRuntime` field with examples
