All notable changes to this project are documented here, in
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) format. Versions are
CHART versions. Image tags move independently and are named in each entry.

This file holds the **ten most recent versions**. Older entries are in
`changelog/`, linked at the [foot of this page](#older-versions).

See [the repository](https://github.com/kostiantyn-matsebora/agent-ops-operator)
for the source and the reference material beside this file.

## [Unreleased]

### Added

- **The chart-rendered Coordinator can own a shared checkout.**
  `coordinator.repositories`, `.workingDir`, `.persistence.workspace`,
  `.toolsets` and `.mcpConfigs`, and `workspace` and `repoContext` on each
  `coordinator.agents` entry. A `workspace: shared` member's `workingDir` now
  resolves against the owner's repositories.
  [Coordinate agents](guides/coordinate-agents.md#own-a-multi-repository-workspace)
- **Console modules.** `overview`, `queues`, `config`, `topology` and
  `conversations`, each one directory holding a backend component and a UI
  component. `console.modules.<id>.enabled` switches one off, and a disabled
  module is never composed. Its routes answer `404` with `module_disabled`.
  [Console](console.md#a-module-is-one-directory)
- **A theme contract.** A theme is a named token set in a registry, and a
  module draws with tokens only. `console.defaultTheme` names the install's
  default and `?theme=` overrides it for one page load.
  [Console](console.md#the-theme-contract)
- **One directory can build several images.** A `Dockerfile.<variant>` ships
  one image per variant, named `<component>-<variant>`.
- **The import check reads any root.** `layering-check.py --root
  platform/console` reads `platform/console/layering.json`, which adds the
  `source` layer in place of the manager's `store`.
- **Per-edge console policies.** With `networkPolicy.enabled`, the frontend
  admits the release namespace and `consoleFrom`, and the backend admits the
  frontend alone.
- **A shared CQRS library under `lib/`.** Modules `cqrs`, `cqrs-command`,
  `cqrs-query`, `cqrs-http`, `cqrs-command-nats`, `cqrs-test` and
  `cqrs-ctrlruntime`, one client per contract (`managerclient`,
  `channelclient`, `stateclient`, `mcpclient`, `workclient` over
  `baseclient`) and the helpers `env`, `sleep`, `log`, `emitcap`, `pending`,
  `selfexclude` and `mcpserver`.
- **A synchronous mode beside the async one.** A sync command or query is a
  pure `func(C)(R, error)` handler. It answers in the request and never
  touches the Transport.
- **Three structural checks over the manager's layout.** Each reads no
  baseline, so a violation fails wherever it is.
  - **The import check** (`layering-check.py`) reads the one table,
    `platform/manager/layering.json`.
  - **The size check** (`size-check.py`) refuses a function past 100 lines or
    a file past 600.
  - **The module start test** (`test/modtest`) composes one module alone and
    shows that a call to an absent module refuses.
  - **`make -C platform/manager test`, `lint` and `layers`** are the one
    spelling of each gate, and CI runs the same targets.

### Changed

- **BREAKING: the console is two images and two workloads.** `agentops-console`
  is retired and replaced by `agentops-console-backend` and
  `agentops-console-frontend`, versioned together.
  - **The backend** is the workload of the console's `ChannelAdapter`. It holds
    the channel, signal, state-read and command identities and a read-only
    Role, and it admits ingress from the frontend alone.
  - **The frontend** is nginx over the static application, with no Go in the
    image. It serves the application and proxies `/api`, the live stream
    included, to the backend. It holds no credential and mounts no token, and
    takes no environment. The browser reaches one origin, so there is no CORS.
  - **Service `agentops-console` is now the frontend's.** The Ingress targets
    `agentops-console`.
  - **BREAKING: the backend is `agentops-console-backend`.** Its Deployment,
    Service, ServiceAccount and Role were `agentops-adapter-<console.name>`.
    The name no longer follows `console.name`, and the adapter contract is
    unchanged. Point anything that named the old Service at `agentops-console`.
  - **The upgrade retires the old backend.** The reconciler creates the new
    pair and deletes the old Deployment and Service
    `agentops-adapter-<console.name>` it owns, so no orphan is left behind. The
    old ServiceAccount, Role and RoleBinding are chart-owned and Helm prunes
    them. Delete them by hand if your tooling does not prune them.
  - **The frontend probes `httpGet /healthz` on port 8081**, a port its policy
    admits with no source, as the manager's probe port is. The first frontend
    probed the page port and the kubelet's probe was dropped on Cilium.
  - **nginx resolves the backend once, at start.** The frontend waits for
    Service `agentops-console-backend`. Restart it if that Service is recreated.
  - **The browser API moved under the module's id**, `/api/<id>/...`. The
    session, login, logout, stream, modules and icons stay under `/api`.
  - **`commandToken` is copied into the console `Channel`'s Secret**, equal to
    the manager's command credential. A render test holds the two equal.
  - **A reply waits for the manager's signal contract** to report `2.7.0`
    (`COMPAT-7` in [the signal contract](contracts/signal-adapter.md#compatibility)) before the
    backend sends `conversationId`.
- **BREAKING: the `classic` look is removed.** The look registry stays with one
  look, `workspace`, and the switcher is hidden while one is registered.
  `console.defaultLook: classic` still renders, with a warning in `NOTES.txt`,
  and falls back to `workspace`. A stored choice of `classic`, or
  `?look=classic`, is skipped and replaced. Any other unknown look fails the
  render.
- **The default theme's status ramp is lighter or darker by a small step**, so
  the four statuses separate in grayscale. Warning and neutral move in the
  light scheme and success and danger in the dark one. Every other token keeps
  its value.

  | Token | Scheme | Before | Now |
  |---|---|---|---|
  | `warning` | light | `#a86400` | `#c47a00` |
  | `neutral` | light | `#6a7178` | `#737b82` |
  | `success` | dark | `#55c98a` | `#6fd9a0` |
  | `danger` | dark | `#f2708a` | `#e85a78` |

- **The console UI is an npm workspace.** The lockfile moved to
  `platform/console`, and the SDK, the shell and each module's UI are packages
  of it. `npm run screenshots` and `npm run demo` run from that root.
- **The manager is a modular monolith.** Six modules, `wiring`, `signals`,
  `channels`, `coordination`, `runtimes` and `conversations`, each in five
  layers (contract, domain, store, handler, trigger), over a kernel and a
  foundation. The HTTP edge moved to `cmd/manager/httpapi`. **No upgrade step
  is needed.** No CRD, route, chart value or contract field changes, and no
  image other than `manager` is rebuilt.
- **Every async manager verb is a typed command with a pure handler.** The
  families moved are `close`, `reopen`, `delete`, `reset-context`, `exit`,
  `coordinate-close`, `escalate` and `signal-inbound`. Each is registered
  once and consumed through `Post`, with no verb switch.
- **The accept is the library's.** `command.Accept`, bound over HTTP by
  `cqrs-http`'s `Async` and `AsyncBatch`, replaces the per-endpoint accept
  code. A `202` still means accepted, not performed. No wire contract moves.
- **The command bus is now the command processor with a `Transport`.** The
  chart's `commandBus` values keep their names.
- **Every Go component is a domain handler plus a thin trigger.** The manager
  and each adapter, signal, gateway and platform component consume `lib/` for
  env, sleep, logging, emitcap and pending, plus the clients' retry and the
  HTTP binding's SSE and auth helpers, instead of their own copies.
- **BREAKING: conversation inputs ride a durable convoy queue.** A
  conversation is one key of the `in.conversation` queue, with one input in
  flight, in order, and none ever dropped. `GET /work` claims the
  conversation's key and `POST /work/done` settles it. The runtime contract
  does not change and no runtime needs a new image. `contracts/runtime.md`
  now names the convoy queue behind `/work`, a wording clarification only.
  - **The record no longer carries a queue.** `spec.inputs`,
    `status.processedInputIds` and `status.inflight.inputIds` are deprecated
    and nothing writes them. `status.inflight` keeps the run id, dispatch
    time, task uid and claim token.
  - **Phase and capacity come from the queue.** `Queued` and `Idle` read its
    count, and deleting a conversation purges its key.
  - **One input is one run.** Consecutive inputs are no longer batched into a
    single unit.
  - **`/state/conversations` serves the waiting inputs** from the queue.
  - **A `kube` installation needs a durable bus.** The `memory` command bus
    loses waiting inputs on a restart and stays valid for tests and one
    replica only.

### Deprecated

- **`Conversation.spec.inputs`, `status.processedInputIds` and
  `status.inflight.inputIds`.** Chart 30.0.0 keeps reading them and a migration
  sweep moves each legacy input to its queue, by input id and on a timer.
  Chart 31.0.0 removes the fields.

### Removed

- **The image `agentops-console` and the values that configured it.**
  `console.image` is ignored.
- **The `classic` look**, its pages, its components and its parity tests.

### Upgrade

1. **Install a durable command bus first** if the install uses
   `stateStore.backend: kube` with `commandBus.backend: memory`.
2. **Apply the CRDs, then upgrade to chart 30.0.0.** No input is lost and no
   downtime is needed. The sweep also catches inputs an old replica writes
   during the rollout.
3. **Wait one release** and confirm no record carries a legacy input.
4. **Upgrade to chart 31.0.0**, which removes the deprecated fields.

{: .ao-callout}
> **Chart 29.0.0 is not a rollback target after the first sweep.** It
> does not read the queue, so it never sees an input the sweep moved.

**For the console split:**

1. **Upgrade the manager and the adapters first.** The console backend needs
   the output-only channel contract and the command surface, which chart
   29.0.0 already carries.
2. **Apply the CRDs**, as for every chart upgrade. The console split adds none.
3. **Upgrade the chart.** The release then does the following.
   - Points the console's `ChannelAdapter` at the backend image, which rolls
     its one Deployment and keeps its Service `agentops-adapter-<name>`.
   - Renders the frontend and its Service `agentops-console`, and points the
     Ingress at it.
   - Adds `commandToken` to the console's Secret.
   - With `networkPolicy.enabled`, renders the backend's policy, which admits
     the frontend alone, and the frontend's.
4. **Nothing an operator holds changes.** The UI token and the reader salt
   stay. A values file that sets only retained keys renders what it rendered.

| Case | Action |
|---|---|
| Anything outside the chart that targets Service `agentops-adapter-<name>` (a hand-written Ingress, a proxy, a port-forward) | point it at `agentops-console`, since the backend now admits only the frontend |
| An authenticating proxy in the release namespace | nothing, the frontend admits the release namespace and `consoleFrom` as before |
| A value of `console.image` | remove it, and set `console.backend.image` and `console.frontend.image` if it was a pin |
| `helm upgrade --reuse-values` from a release before the split | pass `console.backend.image.repository` and `.tag`, and `console.frontend.image.repository` and `.tag`, explicitly. The reused values carry none, and the render refuses an empty image rather than deploying one |
| `console.defaultLook: classic` | set `workspace` or drop the value, to silence the warning |

**Rollback.** Roll the chart back to the previous release.

- The `ChannelAdapter` returns to the old image and the old policy.
- The chart-rendered frontend objects go with the release.
- **The `commandToken` key stays in the console's Secret** and does nothing.
- **A manual image pin does not roll back with the chart**, so any frontend
  object left behind is deleted by name. That is the Deployment
  `agentops-console-frontend`, the Service `agentops-console` and the
  NetworkPolicies `agentops-console` and `agentops-console-backend`.
- The `SignalAdapter` and its token stay and are harmless, since the old
  console served both identities.

## [29.0.0] — 2026-12-19

**BREAKING.** Five `/channel/*` write routes retire. Read
[Upgrade](#upgrade) before you roll this out.

Images: `manager` 0.69.0, `console` 0.49.0, `channel-telegram` 0.30.0,
`gateway-telegram` 0.8.0, `signal-telegram` 0.8.0, `runtime-pi` 0.5.0.
Every other image is unchanged.

### Added

- **Optional Strata provider for the pi runtime.** `pi.strata.enabled` loads
  the `pi-strata` extension, discovering models from a Strata server and adding
  its reasoning levels, sessions, shared prefixes and turn priority. Off by
  default, mutually exclusive with `pi.alibabaCloud`. Image `agentops-runtime-pi`.
- **Optional Alibaba Cloud (Qwen) provider for the pi runtime.**
  `pi.alibabaCloud.enabled` loads the `pi-alibaba-models` extension, seeding the
  Coding Plan or DashScope credential and resolving Qwen models such as
  `qwen3.7-max`. Off by default. Image `agentops-runtime-pi`.
- **A dedicated command surface, `/command/conversations/*`.** Five routes —
  `close`, `reopen`, `delete`, `reset-context` and `read` — each guarded by a
  new `COMMAND_TOKEN` credential, constant-time compared, never a channel
  binding. A single-conversation command requires `actor` in its body (1–256
  printable bytes) and accepts an optional `conversationId` precondition,
  refused `409` on a name reused since.
- **`GET /signal/threads?channel=&threadId=`.** Resolves a signal adapter's
  own thread id to the conversation and correlation id behind it. Every
  `/signal/*` response now carries `X-Agentops-Signal-Contract: 2.7.0`.
- **A `chat` signal may carry `conversationId`.** It then addresses an
  existing conversation as a reply instead of starting a new one, dropped on
  an unknown conversation, a correlation mismatch, a closed conversation, an
  unbound channel, or the channel's own post echoing back.
- **The console speaks both new surfaces.** It replies and originates over
  `/signal/inbound`, and closes, reopens, deletes and marks read over
  `/command/*` with its own copy of `COMMAND_TOKEN`. `GET /api/session` gains
  `canCommand`.
- **`commandAuth` chart values** render the `COMMAND_TOKEN` Secret and the
  console's projected copy, following the same three-source rule as the
  chart's other credentials.

### Removed

- **BREAKING: `POST /channel/inbound` and the four
  `/channel/conversations/{name}/*` write routes retire.** `reopen`, `delete`,
  `reset-context` and `read` move to `/command/conversations/*`. A reply or an
  origination moves to `/signal/inbound`. Each retired route answers `410`
  naming its replacement for one manager release, then `404`. Wire contract
  `"3"` is accepted alongside `"4"` for that same release.

### Upgrade

1. **A channel adapter stops posting replies.** Pair it with a signal
   adapter that resolves `conversationId` via `GET /signal/threads` and
   posts on `/signal/inbound` instead, before this release's grace period
   ends.
2. **A caller of the retired `/channel/*` write routes switches to
   `/command/*`.** It needs the new `COMMAND_TOKEN` credential and an
   `actor` on every single-conversation call.

## [28.0.0] — 2026-12-15

**BREAKING.** Every object kind that has a spec gains `spec.icon`, and the CRDs
must be applied before `helm upgrade`. Read [Upgrade](#upgrade) first.

Images: `manager` 0.68.0, `console` 0.48.0, `channel-telegram` 0.29.0,
`housekeeping` 0.5.0, `runtime-pi` 0.4.0, `runtime-claude` 0.15.0,
`runtime-claude-cli` 0.3.0, `runtime-ollama` 0.3.1. Every other image is
unchanged.

### Added

- **A Coordinator entry may share its parent's workspace.** `agents[].workspace: shared`
  mounts the member on its workspace OWNER's subdirectory instead of resolving
  its own. The member gets no init container, credential or clone of its own.
  The owner is the first non-sharing ancestor along `causedBy`, resolved once
  at the member's creation.
  `agents[].repoContext: omit` additionally stops the member's runtime from
  loading the checkout's repository context. That covers CLAUDE.md, rules,
  skills, commands, hooks and settings.
  Both fields default to today's behaviour (`own`, `load`), so no existing
  Coordinator changes.

- **BREAKING: `spec.icon` on `Pipeline`, `Coordinator`, `AgentCapability`,
  `AgentProfile`, `AgentRuntime`, `Channel`, `ChannelAdapter`, `SignalSource`,
  `SignalAdapter`, `MCPToolset` and `MCPConfig`.** A reference string in one
  of four forms — `aops:<name>` (the built-in set), `<set>:<name>` (a public
  icon set, fetched and stored once by the manager, never by a browser), a
  `http`/`https` URL (fetched and stored the same way), or an emoji/text.
  Every chart-shipped object of these kinds now declares one. An object with
  none wears its kind's default. `Conversation` and `Signal` carry no field
  of their own — each inherits the resolved icon of what originated it,
  live. See [Upgrade](#upgrade).

### Changed

- **Every console surface draws an icon for every kind**, not only a
  Pipeline's. The per-CRD-kind glyph table is gone — an object with no
  declared icon shows its kind's own default instead of a generic class
  glyph or a blank space. The topology graph's own component and
  infrastructure classes keep their own glyphs, unchanged.

- **The runtime specification is version 5.1.0.** It adds `RT-5` and `RT-5.1` for
  the new `repoContext` work-unit field. A runtime that ignores the field keeps
  working. Every shipped runtime conforms.

### Upgrade

1. **Apply the CRDs before `helm upgrade`.** Helm never upgrades an installed
   CRD, and without the new `spec.icon`, `agents[].workspace` and
   `agents[].repoContext` fields the API server silently prunes them from any
   object that declares them.

   ```sh
   kubectl apply -f chart/crds/
   ```

   ```powershell
   kubectl apply -f chart/crds/
   ```

2. **The manager now fetches an icon on its own.** A `<set>:<name>` or URL
   reference is fetched once, by the manager, from `api.iconify.design` or the
   named host. The fetch is on by default. To run fully air-gapped, set
   `global.agentops.iconFetch.enabled: false` and every such reference stays on
   its kind's default icon.

## [27.0.1] — 2026-12-11

Images: manager 0.67.2. Every other image is unchanged.

### Changed

- The runtime specification is version 5.0.0 (`API-3.1`, `MGR-7`): a unit that
  carries the handle runs in that context whatever its framing, and the manager
  sends it on every unit. Every shipped runtime already conforms, each with a
  test. A runtime you built that resumes only a reply-framed unit stops
  conforming.

### Fixed

- **A conversation's runtime now sees its own context on every turn.** The
  manager sent the runtime's context handle only for a person's reply, so a
  Coordinator member's result (a task) ran in a fresh context on a runtime that
  opens a session per unit — `runtime-pi`, the default. Its report then replaced
  the conversation's real handle, and the person's next message continued a
  context holding only the members' results: the agent said it could not see
  the earlier messages. The manager now sends the handle on every unit once the
  conversation has one. `runtime-claude` kept one session open in the pod and so
  hid the gap while the pod lived. No value changes and no upgrade step.

## [27.0.0] — 2026-12-10

Images: manager 0.67.1, console 0.47.1, housekeeping 0.4.0, channel-telegram 0.28.1,
runtime-claude 0.14.0, runtime-claude-cli 0.2.0, runtime-copilot 0.3.0,
runtime-ollama 0.3.0, runtime-pi 0.3.0, workspace-sync 0.1.0. Every other image is unchanged.

### Changed

- **The chart-rendered `Coordinator` now carries default limits.** `coordinator.limits`
  was empty, so a coordinator conversation had no ceiling. One ran 136 turns on a single
  alert and posted a message per turn. The defaults are `maxAgents: 10`, `maxTurns: 10`
  and `deadline: 2h`. A conversation past one closes `budget-exceeded` and escalates a digest.
- **Two new coordinator limits.** `limits.maxMemberTurns` (default 10) caps the model
  turns one member may take for one task, and fails that run with the limit as its reason.
  `limits.maxParallelMembers` (default 5) refuses an `invoke` past that many working
  members with a retryable 409. The pi runtime now enforces the work unit's new
  `turnLimit`. The copilot runtime cannot and logs that it did not.
- **`maxTurnsPerRun` on a Pipeline, a Coordinator or an AgentCapability.** The ceiling on the
  model turns of one run, meaning one signal or one message. Unlike the profile's
  `maxTurns`, the pi runtime enforces it. Unset imposes none. The chart does not set it,
  so state it on the Pipeline or capability you want bounded.
  - **To keep the old behaviour**, set the limit to `0` (`""` for `deadline`) under
    `coordinator.limits`. Each key overrides alone.

### Fixed

- **A Coordinator root past its budget is no longer stuck, and no longer closed.** The budget was
  fixed when the conversation was created, so a root that lived past its `deadline` never ran a
  queued reply or recurrence again, and could not close either. Now a person's message, the initial
  signal and each recurrence open a fresh budget window: `maxTurns` counts from that input and
  `deadline` moves to the input plus its window. `maxAgents` stays a lifetime count of distinct
  members. A limit hit escalates once per window and closes neither the root nor its members, and the
  deadline does not apply to a root that has already escalated. No chart value changes. The
  Conversation status gains `budget.deadlineWindowSeconds` and `budget.windowStart`, so apply
  `chart/crds/` on upgrade as usual.

### Security

- **BREAKING.** **The manager's chart Role grants no verb on `serviceaccounts`.** The grant
  was unused — no reconciler calls, watches or lists the type — and
  contradicted `docs/concepts.md`'s and `.claude/rules/wiring.md`'s existing
  claim that the manager holds no such RBAC. Nothing to migrate: removing an
  unused grant changes no existing behaviour.

### Upgrade

1. The new coordinator limits and `turnLimit` are new CRD fields. Apply the CRDs:

   ```sh
   kubectl apply -f chart/crds/
   ```

   ```powershell
   kubectl apply -f chart/crds/
   ```

## [26.0.0] — 2026-11-28

Images: manager 0.67.0, workspace-sync 0.1.0 (new), runtime-claude 0.14.0,
runtime-claude-cli 0.1.2, runtime-ollama 0.3.0, runtime-copilot 0.3.0,
runtime-pi 0.3.0. Every other image is unchanged.

### Added

- **An agent can run from more than one repository.** `repositories[]` on
  `AgentProfile` and `AgentCapability`, each entry `{name, url, ref, auth,
  keepGit}`. A capability's list REPLACES the profile's, never merges. One
  repository clones to `/workspace`, two or more each clone to
  `/workspace/<name>/`. `agentFile: {repo, path}` names the agent
  definition's location, exclusive with `agent`. `workingDir` picks which
  repository the agent starts in, valid only with two or more resolved.
  `prompt`/`replyPrompt` take an optional `<repo>:<path>` qualifier. A
  dangling `agentFile.repo` or `workingDir` fails `Ready` on the `Pipeline`
  or `Coordinator` naming it, before any pod is built.
- **A new component, `platform/workspace-sync`** (`agentops-workspace-sync`),
  clones every repository in an init container before the runtime starts. It
  is the only holder of a repository's git credential — `REPO_CRED_<n>`,
  `valueFrom` on that container alone, never the agent container or a
  sidecar. A completed clone is left untouched on a pod restart, whatever
  `keepGit` says, so an agent's uncommitted edits survive it. `keepGit:
  false` clones at depth 1 and removes `.git`.

### Changed

- **BREAKING. The workspace moves from `/data/workspace` to `/workspace`.**
  Every runtime stops cloning. `REPO_URL`, `REPO_REF` and `GIT_*` leave the
  runtime contract, replaced by `WORKSPACE` (always) and `START_DIR` (when
  `workingDir` resolves). The work unit carries `agentFile` as an absolute
  path.

### Deprecated

- **`AgentProfile.spec.repository`**, kept as shorthand for a one-entry
  `repositories` list carrying the name `default`. Both spellings on one
  profile are refused.

### Upgrade

1. **Delete every `Conversation` before upgrading.** claude-code keys stored
   transcripts by working directory, so every context stored under
   `/data/workspace` is stranded by the move. No migration is provided.
2. **Apply the CRDs before `helm upgrade`**: `kubectl apply -f chart/crds/`.
   Helm never upgrades an existing CRD on its own.
3. **Re-pin any `workingDir` or `agentFile.repo` value** against the
   `repositories[]` list it now names. Move `repository` to `repositories`
   at your own pace — the deprecated field keeps working.
4. **A `persistence.workspace` claim already in use needs no resize or
   move.** Only the path mounted from it inside the pod changes, and step 1
   already cleared any checkout under the old one.
5. **Rolling back** to the previous chart version needs the same first step
   in reverse: delete every `Conversation` created under the new release,
   since their transcripts sit under `/workspace`.

## [25.0.0] — 2026-11-22

Images: manager 0.66.0, console 0.46.0, channel-telegram 0.28.0.

### Added

- **A testing station in the delivery workflow.** Between implement and fix, a
  session runs the unit, system and e2e tests, measures the coverage of the lines
  the pull request adds against floors of 90, 70 and 50 percent, and has a
  different model write what is missing. Behaviour that depends on the model is
  tested against a real one. The fixing loop now also merges the base branch in.
  Delivery tooling only: no chart value, image or CRD changes, and no upgrade step.

### Changed

- **The Home Assistant bundle's MCP server now defaults to streamable HTTP at
  `/api/mcp`.** It was the legacy SSE transport at `/mcp_server/sse`, and a
  POST there is refused with `405`, which is all the pi runtime (the default
  runtime) can send. `ha-control` and every agent bound to `ha-api` lost all its
  Home Assistant tools under pi, silently. `home-assistant.mcp.transport: sse`
  keeps the old endpoint for a runtime that speaks it, and a `home-assistant.mcp.url`
  you set is untouched. `home-assistant.mcp.transport: http` with no `url` used
  to resolve to `/mcp`, which Home Assistant does not serve, and now resolves to
  `/api/mcp`.
- **BREAKING.** A conversation's `ID` is now its system identity, minted once
  by the backend at `Create` and never reused. `Name` stays the readable
  word-chain — the store key and the pod name — reusable once a prior life
  under that name is deleted. Every internal reference moves to `ID`: the
  workspace subpath, `CONVO_ID`, the runtime pod's
  `agentops.dev/conversation-id` label, op ids and `causedBy.Parent`. The
  signal and chat correlation key, formerly `ConversationID`/`conversationId`,
  is renamed to `CorrelationID`/`correlationId` throughout the API types, the
  CRD and both contract pages. The channel adapter wire field
  `conversationId` is repurposed to carry the new system identity instead of
  the correlation key — the correlation key moves to a new `correlationId`
  field on the same operation. The channel adapter contract moves to wire
  `contract=3`, and an adapter still declaring `contract=2` is refused `400`.

### Fixed

- **The console lost the parent-child relation between a Coordinator root and
  its members.** A member's `causedBy.parent` is its parent's system ID now, and
  the console's tree, scopes, breadcrumbs and Coordinator counts resolve it by
  name, so every member sat at the top level beside its root. The console's API
  names the parent by name again, and a member counts toward its root's
  Coordinator.
- **A Coordinator's `aops` tool calls were refused with "token does not match
  the declared identity".** The chart's `aops` MCPConfig forwards `CONVO_ID` as
  the caller's identity, which is now the conversation's system ID, and the
  `/coordinate/*` handlers still looked the caller up by name. They now
  resolve the caller by ID. The token is still derived from the name, and a
  target a tool names stays a name.
- **`runtime-claude` read a failed resume against an unreadable context store as
  `continued`.** The vendor opens a new session and returns its id on the error
  result, and that id was counted as a recovery, so the outage check never ran. A
  failed turn now counts as recovered only when it says something, and the run
  reports the outage. Takes effect with the next `runtime-claude` image.

### Upgrade

1. **Delete every `Conversation` before upgrading.** The old CRD has no
   `correlationId` field, and `kubectl apply` would prune it from any object
   still carrying the renamed one.
2. **Apply the CRDs before running `helm upgrade`**:
   `kubectl apply -f chart/crds/`. Helm never upgrades an existing CRD on its
   own.
3. **Rolling back** to the previous chart version needs the same step in
   reverse: delete every `Conversation` again first, since the old CRD would
   otherwise prune `spec.correlationId` from each one.

## [24.0.0] — 2026-11-22

Images: manager 0.66.0, console 0.46.0, runtime-pi 0.2.0, runtime-ollama 0.2.0. Every other image is unchanged.

### Added

- **`maxActiveMembers` (`MAX_ACTIVE_MEMBERS`, default `5`) bounds Coordinator
  members on their own pool**, separate from `maxActiveConversations`. A
  member is a conversation an `invoke` created, `spec.causedBy` set.
- **Model limits as chart values.** `contextWindow` and `maxOutputTokens`, on
  the `pi` and `ollama` bundles and in `global.agentops.runtimeDefaults`, the
  bundle's own value winning. `pi` writes them into its `models.json` entry
  (it assumed 128000 and 16384 otherwise). The bundle defines them, 400000 and
  128000, for its default model. `ollama` takes `contextWindow` as the new name
  of `numCtx` and sends `maxOutputTokens` as `num_predict`. `claude`,
  `claude-cli` and `copilot` have no setting and refuse the value on their own
  bundle. `0` leaves a runtime's own behaviour.
- **`global.agentops.platformNodeSelector` places every platform pod.** The
  manager, NATS, the Telegram gateway and every MCP server take it as their
  `nodeSelector`, and a component's own `nodeSelector` replaces it for that
  component. The default is empty, so nothing about an install changes until it
  is set. Adapters, signals and the console are not covered, because the
  manager builds their pods from their own resources.

### Changed

- **BREAKING (capacity): runtime-pod capacity is now two independent pools.**
  `maxActiveConversations` keeps its default of `5` and now counts
  conversations only. Coordinator members draw from the new
  `maxActiveMembers` pool instead, so total simultaneous pods can reach 10
  where it was 5. Admission, FIFO ordering, idle eviction and the
  freed-slot pickup all run per pool — a full pool never blocks the other.
  The `agentops_runtime_slots_in_use` and `agentops_runtime_slots_max`
  gauges gain a `pool` label (`conversations`, `members`), and the old
  unlabelled series are retired in this same change.

- **The command bus delivers with plain JetStream and a sequential convoy.**
  A message is stored once and its task is a record. Order per key comes from
  a temporary convoy queue per key with one consumer and one message in flight,
  and redelivery from the broker's own acknowledgement wait. Accepting work no
  longer waits on any consumer's view, which is what stopped every producer when
  a replica's view stalled. Delivery mode is configuration per message type, so
  a new type needs a routing entry and no change to the bus. The `Bus` interface
  is unchanged. The per-invocation in-flight cap of the `conv` queue is dropped.
  The consumer pool's concurrency bounds parallel handlers.
- **A message is never processed for ever.** `commandBus.handlerTimeout`
  (default `5m`, `COMMANDBUS_HANDLER_TIMEOUT`) bounds each message. At the
  deadline the handler's context is cancelled and the attempt fails with a
  retryable code. While a handler runs, the pool keeps its lease alive.
- **The earlier bus's streams are deleted by the manager.** On start the bus
  deletes `<scope>_cmdbus_log` and `<scope>_cmdbus_dead` if they exist, and logs
  which it removed. Nothing reads them any more. What they held, work accepted
  but not yet run by the earlier backend, is not handed to the new one.

### Fixed

- A turn that stops on `length` with no text now fails the run naming the token
  counts, on `pi` and `ollama`, instead of "no answer".
- `pi` reports `tokensIn` as the contract defines it, cache parts included, so
  the console's "Fresh" column is no longer negative, and reports each tool
  call's `resultBytes`, so "Result size" is filled.
- **A closed conversation no longer serves work, so it stays closed.** A runtime
  pod still polling when `/close` landed, with an input queued before it, was
  handed that input, and dispatching it wrote `Working` over `Closed`. Closed is
  sticky until a reopen, so the conversation never read Closed again and its pod
  ran on until its idle timeout. The work endpoint now answers nothing for a
  closed conversation.
- **A command bus that cannot accept messages no longer stops conversations
  from starting.** A reconcile posted to the chat channels (topics, the thread
  entries, member results) before it created the agent's pod, all on one
  deadline. With the bus stuck, the first post used the whole deadline, the
  pod was never created, and every slot stayed free while conversations waited
  (#527). The chat steps now share a short budget (ten seconds) and starting
  the agent comes after them within the rest of the reconcile.
- **Reading a conversation's runs no longer creates a NATS consumer per
  call.** Each read, trim and cascade listed the runs bucket's keys, which made
  the server create and delete a consumer. During a disturbance a quarter of
  those never delivered, so a reconcile almost never completed, and the dead
  consumers piled up (637 on one stream). The runs are now served from a
  watch-fed mirror, like the conversation records. The orphan sweep also
  trims a conversation holding more than its ten runs back to ten, which clears
  what failed trims left behind.
- **The manager's watch on the state store backs off instead of retrying every
  second.** A mirror whose watch could not be opened retried once a second,
  per bucket and per replica, and every attempt that timed out could leave a
  consumer behind on the NATS server. After a storage disturbance that grew
  to about two thousand dead consumers on one bucket and kept the manager's
  list reads timing out. The pause now doubles on each failure up to 30
  seconds and starts over once a watch has delivered. The same applies to the
  command bus's queue mirror.
- **One stuck call no longer stops every conversation from starting or
  closing.** The conversation controller reconciled one conversation at a time
  with no time limit, so a single call that never answered held the only
  worker and everything behind it waited, with free capacity (#527). It now runs
  four workers, each reconcile has a two-minute deadline that turns a hang into
  a retried error, and the active-conversation cap is decided and claimed in
  one guarded step so parallel workers cannot exceed it.

### Upgrade

- **To hold today's total pod count, lower `maxActiveConversations` and
  `maxActiveMembers` between them.** Each has a minimum of `1`. Size node
  resources for the sum of both, not for `maxActiveConversations` alone.
- **A Prometheus rule or dashboard reading `agentops_runtime_slots_in_use`
  or `agentops_runtime_slots_max` with no `pool` label stops matching.** Add
  `pool="conversations"` to keep today's reading, or sum both pools to
  recover the old combined figure.

## [23.0.0] — 2026-11-21

Images: console 0.44.0. Every other image is unchanged.

### Changed

- **BREAKING (console only): `GET /api/conversations` drops `showClosed` and
  `rootTotal`.** A browser's stored `showClosed` preference is harmless and
  ignored.
- **The console's Open scope replaces All**, and is the default. It lists
  root conversations with `phase≠Closed`. Closed rows no longer show behind
  a "Show closed" toggle on any other scope — the toggle and its stored
  preference are gone, and Open excludes them the same way Working, Mine and
  Errored already did.
- **Every inbox badge, Open's and Closed's included, counts unread roots.**
  The Closed badge used to count every closed root, read or not — it now
  matches every other scope and counts only the unread ones.
- **"Archive" reads "Closed"** in every user-visible string: the inbox row,
  the thread banner, the close dialog and the `/close` chip.
- **Selection counts roots.** "N selected", the button suffixes and the
  dialog titles count selected roots. A member carries no selection control
  and cannot be selected. The dialogs still name the member count the
  cascade reaches, on its own line.

## [22.0.0] — 2026-11-19

Images: manager 0.64.0. Every other image is unchanged.

### Changed

- **Demo mode runs one manager and one NATS server.** `global.demo.enabled`
  defaults `replicas`, `nats.replicas` and `nats.storageReplicas` to `1`, so the
  demo schedules on a single node. The manager's required anti-affinity is
  rendered only above one replica. A value you type still wins in both modes.
- **`nats.storageReplicas` is new** and sets how many servers keep a copy of each
  stream, apart from the pod count. It defaults to `3`. Scaling the pods no longer
  changes it.
- **Breaking:** outside demo mode `nats.replicas` below `3` is refused, and so is
  `nats.storageReplicas` above `nats.replicas`.

### Fixed

- The manager no longer carries a replica count of its own. The command bus's
  hardcoded `3` and the state store's drift check are gone. Both take the count
  the chart passes (`NATS_REPLICAS`, `COMMANDBUS_NATS_REPLICAS`), so a one-server
  install works.
- A one-replica NATS runs standalone, without cluster routes it waits on forever.
- The manager no longer exits when NATS is not up yet. It retries the connection
  and waits, and the chart's probes decide how long that may last.

### Upgrade

- **Outside demo mode, `nats.replicas` below `3` now fails the render.** Set it to
  `3` or more. An install that ran one NATS pod on purpose must either move to
  three or turn demo mode on.
- **`nats.storageReplicas` is new and defaults to `3`.** It is how many servers
  keep a copy of each stream. The manager applies it to the streams that exist
  when it starts, so a changed value takes effect on the next manager start.
  Raise `nats.replicas` before you raise it, and lower it before you lower
  `nats.replicas`.

## [21.0.0] — 2026-11-19

Images: manager 0.63.0, console 0.43.0, signal-k8s-events 0.7.0, runtime-pi
0.1.0. Bundle kubernetes 0.4.3.

**The console opens on the new `workspace` look.** A viewer who has chosen
nothing gets it. The Look switcher in the header, or a `?look=classic` link,
still gives the old one, and a stored choice always wins. To make `classic`
the install's default, set `console.defaultLook=classic`.

**BREAKING. The default runtime is now pi, not claude.** A route that names no
`runtimeRef` runs on `agentops-runtime-pi` 0.1.0, on provider `anthropic` with
model `claude-sonnet-5`. The `claude` runtime stays on and a route selects it
with `runtimeRef: claude`. Read [Upgrade](#upgrade) before upgrading.

### Added

- **A fifth runtime: `agentops-runtime-pi` 0.1.0, shipped as the `pi`
  bundle.** ON by default and flagged `default: true`, so the `default`
  `AgentRuntime` is a copy of it. `pi.provider` (default `anthropic`) and
  `pi.model` (default `claude-sonnet-5`) select the model, and the credential
  is the Secret `agentops-pi` with the key `apiKey`, or
  `pi.credentialsSecret.token` to have the chart create it. A route selects
  the runtime with `pipelines[].runtimeRef: pi`. Pi reads
  `.claude/agents/<agent>.md`, the same path and composition rules as the
  reference runtime, and reaches bound MCP servers through the vendor's
  `pi-mcp` package. State lives under `.pi/agent/sessions/**`, declared to
  `context-sync` by the bundle.
- `pi.piCode` (default `true`) lets pi read a checkout's `.claude/` the way
  Claude Code does, through the `pi-code` package. It adds no tool, and the
  allowlist still gates every tool call. A hook in the repository's
  `.claude/settings.json` runs as a shell command in the pod, and the
  allowlist does not apply to it. Set `pi.piCode: false` to turn this off.
  See [Residual risk](security.md#residual-risk).

### Upgrade

Create the credential before you upgrade, in the namespace runtime pods run in:

```sh
kubectl -n agent-ops-conversations create secret generic agentops-pi \
  --from-literal=apiKey=$ANTHROPIC_API_KEY
```

```powershell
kubectl -n agent-ops-conversations create secret generic agentops-pi `
  --from-literal=apiKey=$env:ANTHROPIC_API_KEY
```

Without it a runtime pod exits at start naming `PI_API_KEY`.

**To keep running on claude**, set `pi.default=false`, and the `default`
runtime is a copy of claude again. Set `pi.enabled=false` to render no pi
runtime at all. Open conversations keep the runtime they started on.

## Older versions

| Archive | Covers |
|---|---|
| [CHANGELOG-20.0.0.md](changelog/CHANGELOG-20.0.0.md) | chart 20.0.0 |
| [CHANGELOG-19.0.1.md](changelog/CHANGELOG-19.0.1.md) | chart 19.0.1 |
| [CHANGELOG-19.0.0.md](changelog/CHANGELOG-19.0.0.md) | chart 19.0.0 |
| [CHANGELOG-18.0.1.md](changelog/CHANGELOG-18.0.1.md) | chart 18.0.1 |
| [CHANGELOG-17.0.0-18.0.0.md](changelog/CHANGELOG-17.0.0-18.0.0.md) | chart 17.0.0 through 18.0.0 |
| [CHANGELOG-15.0.0-16.0.0.md](changelog/CHANGELOG-15.0.0-16.0.0.md) | chart 15.0.0 through 16.0.0 |
| [CHANGELOG-14.0.1.md](changelog/CHANGELOG-14.0.1.md) | chart 14.0.1 |
| [CHANGELOG-14.0.0.md](changelog/CHANGELOG-14.0.0.md) | chart 14.0.0 |
| [CHANGELOG-13.4.0.md](changelog/CHANGELOG-13.4.0.md) | chart 13.4.0 |
| [CHANGELOG-13.3.0.md](changelog/CHANGELOG-13.3.0.md) | chart 13.3.0 |
| [CHANGELOG-13.2.0.md](changelog/CHANGELOG-13.2.0.md) | chart 13.2.0 |
| [CHANGELOG-13.1.1.md](changelog/CHANGELOG-13.1.1.md) | chart 13.1.1 |
| [CHANGELOG-13.1.0.md](changelog/CHANGELOG-13.1.0.md) | chart 13.1.0 |
| [CHANGELOG-13.0.1.md](changelog/CHANGELOG-13.0.1.md) | chart 13.0.1 |
| [CHANGELOG-13.0.md](changelog/CHANGELOG-13.0.md) | chart 13.0.0 |
| [CHANGELOG-11.0-12.0.md](changelog/CHANGELOG-11.0-12.0.md) | chart 11.0.0 through 12.0.0 |
| [CHANGELOG-channel-telegram-0.24.2.md](changelog/CHANGELOG-channel-telegram-0.24.2.md) | channel-telegram 0.24.2 |
| [CHANGELOG-9.0-10.0.md](changelog/CHANGELOG-9.0-10.0.md) | chart 9.0.0 through 10.0.0 |
| [CHANGELOG-8.0.md](changelog/CHANGELOG-8.0.md) | chart 8.0.0 |
| [CHANGELOG-5.22-7.0.md](changelog/CHANGELOG-5.22-7.0.md) | chart 5.22.0 through 7.0.0 |
| [CHANGELOG-5.0-5.21.md](changelog/CHANGELOG-5.0-5.21.md) | chart 5.0.0 through 5.21.0 |
| [CHANGELOG-1.0-4.0.md](changelog/CHANGELOG-1.0-4.0.md) | chart 1.0 through 4.0.0 |
