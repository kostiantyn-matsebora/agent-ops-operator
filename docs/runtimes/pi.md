---
title: pi
permalink: /runtimes/pi/
description: >-
  A pi runtime. Your agents run on the pi coding agent SDK, through whichever
  model provider you choose — the same Pipelines, the same toolsets, a
  different vendor.

next:
  eyebrow: Next
  title: Put an agent to work
  body: >-
    A Pipeline names what starts work, what it may reach, where it answers —
    and, with `runtimeRef`, which runtime executes it.
  url: /agent-ops-operator/guides/pipeline/
---

**This is a runtime, not an integration.** It starts no work and answers on no
surface. It is what EXECUTES an agent — one of the runtimes this chart
ships.

It conforms to the [runtime specification]({{ '/contracts/runtime/' | relative_url }}), version
5.2.0.

**With this bundle, agent-ops runs a route on pi.** Each conversation gets a
`runtime-pi` pod, and the manager hands it work.

The pod drives the [pi](https://github.com/earendil-works/pi) SDK, in process.
Pi runs the loop and the tools, against whichever model provider you configured
— unlike every other runtime here, pi is not tied to one vendor's account.

**Pi is the default runtime.** A route that names no `runtimeRef` runs on it, and
a route names `runtimeRef: claude` to run on the other one.

![The manager hands a work unit to runtime-pi, which resumes a pi SDK session by its own minted id, checks every tool call against a deny-by-default hook, and reaches bound MCP servers through its own pi-mcp client.]({{ '/assets/img/runtimes/pi-light.svg' | relative_url }}){: .ao-diagram}

## What you get

| You get | Which means |
|---|---|
| **A choice of model provider** | `pi.provider` + `pi.model` pick pi's own provider and model id. One SDK, many backends. `pi.alibabaCloud` adds Alibaba's Qwen models through the `pi-alibaba-models` extension. `pi.strata` adds a Strata server through `pi-strata`. |
| **The same tools** | `Read`, `Grep`, `Glob`, `Edit`, `Write` and `Bash` are translated into pi's own built-ins, so `agentops-observe`, `agentops-shell` and `agentops-edit` mean the same thing here as on the other runtimes. |
| **The same MCP servers** | Every `MCPConfig` a Pipeline binds is connected from the same `mcp.json`, through the vendor's `pi-mcp` package, secrets resolved in the pod. |
| **Permissions enforced per call** | the route's allowlist is a `tool_call` hook every call passes through, deny by default. |
| **Conversations that continue** | each context gets its own minted session id, and a follow-up unit resumes the same session from disk. |
| **A route-by-route choice** | `runtimeRef: claude` on the Pipelines that should run on the reference runtime. The rest run here. |

**The vendor's vocabulary never reaches your wiring.** Pi names its built-in
tools `read`, `write`, `edit`, `bash`, `grep`, `find`. A Pipeline goes on
binding `Read`, `Bash`, `mcp__<server>__<tool>`. The translation happens
inside the runtime, once.

## Live trace

Thinking, reply text and tool calls all stream live, including partial
tool output, as the manager's optional
[live trace]({{ '/contracts/runtime/#post-worktrace' | relative_url }}). A
console tab subscribed to it shows the run as it happens, not only its
finished result.

## It is on by default

**You need a credential, and nothing else.** The provider defaults to
`anthropic` and the model to `claude-sonnet-5`. Create the Secret the runtime
reads, `agentops-pi` with the key `apiKey`, in the namespace runtime pods run in:

```sh
kubectl -n agent-ops-conversations create secret generic agentops-pi \
  --from-literal=apiKey=$ANTHROPIC_API_KEY
```

```powershell
kubectl -n agent-ops-conversations create secret generic agentops-pi `
  --from-literal=apiKey=$env:ANTHROPIC_API_KEY
```

**Or supply the token to the chart and it creates the Secret**, release-managed:
`--set pi.credentialsSecret.token=placeholder-token`. The runtime reads it as
`PI_API_KEY`, and exits at start naming the variable when it is missing.

Another provider or model is two values:

```sh
helm upgrade --install agent-ops oci://ghcr.io/kostiantyn-matsebora/charts/agent-ops-operator \
  -n agent-ops --create-namespace \
  --set pi.provider=anthropic \
  --set pi.model=claude-sonnet-5
```

```powershell
helm upgrade --install agent-ops oci://ghcr.io/kostiantyn-matsebora/charts/agent-ops-operator `
  -n agent-ops --create-namespace `
  --set pi.provider=anthropic `
  --set pi.model=claude-sonnet-5
```

A route can name the other runtime:

```yaml
pipelines:
  - name: release-notes
    profile: k8s-engineer
    runtimeRef: claude          # this route runs on the reference runtime
    signalSources: [console]
    channels: [console]
    toolsets: [agentops-observe, k8s-observability]
    mcpConfigs: [k8s-api]
```

**To hand the default back**, set `pi.default=false`. Every route naming no
`runtimeRef` then runs on the first configured runtime, which is claude, and
pi stays selectable as `runtimeRef: pi`.

**To turn pi off**, set `pi.enabled=false`, and claude is the only runtime.

## What it needs

| Value | Is |
|---|---|
| `pi.provider` | the model provider, by pi's own provider id. Default `anthropic`. Setting it empty fails the render |
| `pi.model` | the model, by the chosen provider's own id. Default `claude-sonnet-5`. Setting it empty fails the render |
| `pi.credentialsSecret.token` | the provider's credential. Set, the Secret is created. Empty, the named Secret is yours to create |
| `pi.piCode` | `true` by default. Lets pi read a checkout's `.claude/` the way Claude Code does, through the `pi-code` package. `false` turns it off |
| `pi.contextWindow`, `pi.maxOutputTokens` | the model's input window and output ceiling in tokens, written into the model's `models.json` entry. They ship DEFINED — `400000` and `128000`, for the default model — so change them with `pi.model`. Without them pi assumes a 128000 window and 16384 output tokens, and a request that outgrows the window gets `max_tokens` of 1 and stops on `length`. `0` leaves the entry bare, pi's defaults. A turn that stops on `length` with no text fails the run, naming the token counts. `global.agentops.runtimeDefaults` takes the same two keys for every runtime that has a setting, and the bundle's own value wins |
| `pi.env` | further knobs, as env entries — `PI_RUN_TIMEOUT_S` (default 3600), and `PI_PROVIDER_API` / `PI_BASE_URL` for a self-hosted or BYOK endpoint |
| `pi.alibabaCloud` | Alibaba Cloud (Qwen) through the `pi-alibaba-models` extension. Off by default. See [Alibaba Cloud (Qwen)](#alibaba-cloud-qwen) |
| `pi.strata` | a Strata server through the `pi-strata` extension. Off by default. See [Strata](#strata) |

**`PI_BASE_URL` points at a self-hosted or BYOK endpoint for the chosen
provider.** `PI_PROVIDER_API` names the API shape it speaks, when that
differs from `pi.provider`'s own default — an endpoint speaking
`openai-completions`, say.

This is the mechanism behind "whichever model provider you configure." The
provider id picks the SDK's defaults, and these two knobs override them.

**`maxTurns` is not a pi control.** A Pipeline's profile bounds a claude run
and an ollama loop by turns.

The runtime logs the turns a route asked for, but enforces none of them. A
run is bounded by `PI_RUN_TIMEOUT_S` (default an hour) and the pod's idle TTL
instead.

**One ceiling is enforced: `turnLimit`.** A coordinator's `limits.maxMemberTurns`
reaches a member's run as the work unit's `turnLimit`.

- pi stops the run when it has used that many model turns and still wants to call a tool.
- The run is reported `failed`. It says it stopped at the limit and carries what the agent had said so far.
- A run that answers on its last turn is a success.

## Alibaba Cloud (Qwen)

![]({{ '/assets/img/logos/alibaba-light.svg' | relative_url }})

**Off by default.** Enabling `pi.alibabaCloud` loads the published
[`pi-alibaba-models`](https://github.com/Fornace/pi-alibaba-models) extension — the
same one a pi session uses for Alibaba — and runs the agent on Qwen models.
The extension owns the provider catalog and auth. The chart states the choice.

| Value | Is |
|---|---|
| `pi.alibabaCloud.enabled` | `false` by default. `true` loads the extension and overrides the top-level provider/model/credential for this runtime |
| `pi.alibabaCloud.provider` | `alibaba-plan` (Coding Plan subscription, an `sk-sp-`/`sk-tok-` key) or `alibaba-cloud` (pay-per-token Cloud API key). Default `alibaba-plan` |
| `pi.alibabaCloud.model` | the model id. Default `qwen3.7-max` |
| `pi.alibabaCloud.region` | `international` (Singapore) or `china` (Beijing). Picks the extension's default endpoints |
| `pi.alibabaCloud.credentialsSecret` | the same shape as the top-level credential. The runtime seeds it into the provider's own auth store |
| `pi.alibabaCloud.contextWindow`, `pi.alibabaCloud.maxOutputTokens` | limits stated OVER the extension's live catalog. Default `1048576` and `65536`, the Plan catalog's Qwen 3.7 Max. `0` keeps the catalog's own limit |
| `pi.alibabaCloud.planOpenAI`, `.planAnthropic`, `.cloudDomain`, `.cloudApiFormat` | explicit endpoint overrides. Empty means the region default |

**The credential never falls back to Anthropic.** With Alibaba enabled the
runtime reads `pi.alibabaCloud.credentialsSecret`, not `pi.credentialsSecret`.
A missing Alibaba credential fails the run at start rather than sending an
Anthropic key to a Qwen endpoint.

Enable it with a Coding Plan key:

```sh
helm upgrade --install agent-ops oci://ghcr.io/kostiantyn-matsebora/charts/agent-ops-operator \
  -n agent-ops --create-namespace \
  --set pi.alibabaCloud.enabled=true \
  --set pi.alibabaCloud.credentialsSecret.token=$ALIBABA_PLAN_KEY
```

Or the Cloud pay-per-token provider in China:

```yaml
pi:
  alibabaCloud:
    enabled: true
    provider: alibaba-cloud
    model: qwen3-max
    region: china
    credentialsSecret:
      token: ""           # reference a Secret you manage
      name: agentops-pi-alibaba
```

**The extension fetches its catalog live** from the endpoint's `/models` list
and infers each model's capabilities. The chart's limits ride the SDK's
`modelOverrides` layer over that catalog, preserving the model's reasoning and
compat. A model absent from the catalog fails resolution, naming it.

## Strata

![]({{ '/assets/img/logos/strata-light.svg' | relative_url }})

**Off by default.** Enabling `pi.strata` loads the published
[`pi-strata`](https://github.com/UltimateBoomer/pi-strata) extension and runs
the agent against a [Strata](https://github.com/UltimateBoomer/Strata) server.
Mutually exclusive with `pi.alibabaCloud` — one provider per runtime.

The extension discovers the server's models and adds Strata's request fields:

- reasoning levels
- sessions (`strata_session`)
- one-shot summaries and side calls (`strata_checkpoint`)
- pinned shared prefixes (`strata_prefix`)
- turn priority (`strata_priority`)

| Value | Is |
|---|---|
| `pi.strata.enabled` | `false` by default. `true` loads the extension and overrides the top-level provider/model/credential for this runtime |
| `pi.strata.model` | the Strata server's own model id, discovered from `GET /v1/models`. Required |
| `pi.strata.baseUrl` | the Strata OpenAI-compatible endpoint, ending in `/v1`. Required |
| `pi.strata.credentialsSecret` | the same shape as the top-level credential. The runtime seeds it into `strata.json` |
| `pi.strata.contextWindow`, `pi.strata.maxOutputTokens` | limits over the discovered catalog. `0` keeps the server's own context window. `maxOutputTokens` defaults to `32768` |
| `pi.strata.reasoning` | a map of pi thinking level to Strata effort (`none`/`low`/`medium`/`high`). Empty keeps the extension's defaults |
| `pi.strata.session` | `true` by default. Sends `strata_session` so Strata knows one conversation's turns |
| `pi.strata.priority` | `strata_priority`, `-20`..`19` (lower first). Empty sends none |
| `pi.strata.prefix` | `off` (default) or `system` — pin the system prompt and tools as a shared prefix |

**The credential never falls back to Anthropic.** With Strata enabled the
runtime reads `pi.strata.credentialsSecret`, not `pi.credentialsSecret`. The
extension reads `strata.json`, never the environment, so the runtime seeds that
file from the chart's env before the extension loads.

Enable it against a Strata server:

```sh
helm upgrade --install agent-ops oci://ghcr.io/kostiantyn-matsebora/charts/agent-ops-operator \
  -n agent-ops --create-namespace \
  --set pi.strata.enabled=true \
  --set pi.strata.baseUrl=http://strata.example.com/v1 \
  --set pi.strata.model=qwen3-32b \
  --set pi.strata.credentialsSecret.token=$STRATA_API_KEY
```

**The extension discovers models live** from the server's `/v1/models` list.

- The chart's limits ride the SDK's `modelOverrides` layer over that catalog.
- A run carries `strata_session` and `strata_priority`: the extension is loaded into the session, where its stream functions read the live session id.
- A model absent from the catalog fails resolution, naming it.

## Reading the checkout's `.claude/`

With `pi.piCode` on, pi loads a repository's CLAUDE.md and its imports,
path-scoped rules, commands, skills, output styles and hooks, as Claude Code
does. The image carries the `pi-code` package for this, pinned to one version.

**It adds no tool.** A session is opened with the tools the composed allowlist
names, so the todo, web and subagent tools the package registers are never
offered to the model, and the permission decision still answers every call.

**It runs what the repositories ship.** The package loads nothing from a
project until the project is approved, and a run with no one to ask cannot
approve. The runtime therefore approves its own workspace — every repository
the conversation resolves, under `/workspace`.

A hook in any of their `.claude/settings.json` is a shell command, and it runs
outside the tool allowlist. Set `pi.piCode: false` when you do not trust what
the repositories your profiles name ship.

**A Coordinator member with no repository context.** A Coordinator entry
marked `repoContext: omit` ([Coordinate agents]({{
'/guides/coordinate-agents/' | relative_url }})) skips `pi-code` and its
workspace approval for that unit alone, even with `pi.piCode: true`. `piCode`
stays a ceiling — `false` turns it off for every unit regardless of
`repoContext`.

## The tools it gives

One allowlist, translated into pi's own built-in names:

| The route binds | Pi gets | And each call is |
|---|---|---|
| `Read` | `read` | approved |
| `Write` | `write` | approved |
| `Edit` | `edit` | approved |
| `Bash` | `bash` | approved, any command |
| `Grep` | `grep` | approved |
| `Glob` | `find` | approved |
| `mcp__<server>__<tool>` | the matching MCP tool | approved, once the server is connected |
| `Bash(<prefix>:*)` | nothing | withheld and logged — pi hands the whole command to its own `bash` tool, with no per-command hook to narrow it against |
| anything else | nothing | denied, and logged |

**A scoped shell pattern grants nothing here.** Unlike the CLI-driven
runtimes, pi offers no prefix-level narrowing on its `bash` tool — a route
that needs an enforced scope belongs on a runtime that can enforce one.

**The hook is deny by default, the same posture as the reference runtime.**
Every `tool_call` is checked against the composed allowlist before it runs,
and an empty allowlist denies everything rather than falling back to pi's
own default of "every tool."

**The agent definition is `.claude/agents/<agent>.md`**, the same path and
composition rules the reference runtime reads.

**`agentops-shell` means the pod's shell.** With whatever the route's
`serviceAccountName` can reach. That is the same posture as the other
runtimes, and it is why the toolsets ship risk-split — see
[the agent's power]({{ '/configuration/#the-agents-power' | relative_url }}).

## Where its context lives

One pi session per conversation, under an id the runtime minted, in the SDK's
own session store beneath `.pi/agent/sessions/**` — the path the bundle
declares to [context sync]({{ '/installation/#storage' | relative_url }}), so
a run works on pod-local storage and the durable volume holds a snapshot.

| The context | The run |
|---|---|
| **found** | resumes, and says so |
| **slow to appear** | re-checked over a few seconds before it is believed gone |
| **gone** | FAILS with a readable reason. No answer is produced from an empty memory |

**The handle is minted, never derived.** Encoding the conversation's name into
it would make it reproducible — and then a lost context could never be
replaced by a fresh one, which is the failure the manager's latest-wins rule
exists to undo.

**Only the session subtree syncs.** Pi's own `auth.json` and
`models-store.json` sit beside the sessions directory and stay empty under
this design, since the credential is env, never OAuth.

## What it costs

| Fact | Consequence |
|---|---|
| **Billing follows the provider** | pi has no billing of its own — tokens, credits or hardware, whatever the chosen `pi.provider` charges. |
| **Every prompt reaches that provider** | the checkout, the tool results and the answer leave the cluster unless the provider is one you host yourself. |
| **The session store is the SDK's** | one directory per session id, snapshotted by context sync. The runtime interprets none of it. |
| **A shell is a shell** | same as the other runtimes. Bind `agentops-shell` where a shell is wanted. |

## Choosing between the runtimes

| | pi | Claude Code | Ollama | GitHub Copilot |
|---|---|---|---|---|
| **Runs on** | whichever provider you configure | Anthropic's API | a model you host | GitHub's API |
| **Data leaves the cluster** | depends on the provider | yes | no | yes |
| **Agent quality** | the chosen provider's | the vendor's | the model's — an operator choice | the vendor's |
| **Tools** | pi's own, translated, plus MCP | claude-code's, plus MCP | the same six, natively, plus MCP | Copilot's, translated, plus MCP |
| **A scoped shell** | grants nothing | enforced by the CLI | grants nothing | enforced per call |
| **Context** | pi's own session store | claude-code's transcripts | the runtime's own | Copilot's context store |
| **Cost per run** | whatever the provider charges | tokens | your hardware | credits |

**Any of them, on one install.** Each Pipeline's `runtimeRef` is the whole
decision. Pi is the one to reach for when the provider itself — not just the
model — is the choice a route needs to make.

### What the bundle renders

<!-- generated: renders bundle=pi -->

```text
# Always
AgentRuntime/pi
```

<!-- /generated -->

One `AgentRuntime`, named `pi`, through the parent chart's shared renderer. It
inherits every release-wide default and carries only what names this vendor:
the image, the credential as environment, the provider and model as
environment, and its own context-sync paths.

No ServiceAccount, no volume. The credential Secret renders only when a token
was supplied.

## Going deeper

- [Run agents on your own backend]({{ '/guides/agent-runtime/' | relative_url }})
  — the contract this runtime implements, for writing your own.
- [GitHub Copilot]({{ '/runtimes/copilot/' | relative_url }}) — the other
  vendor-SDK runtime, for the lanes a vendor's agent suits.
- [Installation]({{ '/installation/' | relative_url }}) — the runtime defaults
  every runtime inherits, and the storage they share.
- [Claude]({{ '/runtimes/claude/' | relative_url }}) — the reference runtime,
  on beside pi and selectable with `runtimeRef: claude`.
