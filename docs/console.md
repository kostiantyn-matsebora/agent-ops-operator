# The agent-ops console

A browser view of the whole install — what is configured, what is running, what
is moving between components right now.

It is **also a channel**, so you can reply to an agent from the screen you are
watching it on, and **also a signal source**, so you can start one.

As a channel, it conforms to the [channel adapter specification](contracts/channel-adapter.md),
version 1.3.0.

It ships as two workloads, a backend and a frontend, **enabled by default**, and is disabled with one value.

```yaml
console:
  enabled: false   # the whole opt-out
```

## What it is, structurally

The console is **two containers**. This page uses the C4 words for them.

| Word | Means here |
|---|---|
| Container | A separately running, deployable unit. The console has two |
| Component | A group of related functionality inside a container, not separately deployable |
| Module | A feature slice of two components, one in each container, kept in one directory |

| Container | Image | Owned by | Holds |
|---|---|---|---|
| Console backend | `agentops-console-backend` | the console's `ChannelAdapter` | the channel and signal adapter components, the browser-facing API, every manager identity and the read-only Kubernetes grant |
| Console frontend | `agentops-console-frontend` | the chart | nginx, the browser bundle and the proxy to the backend. **No Go, no credential and no token** |

The frontend is the single entry. It serves the application and proxies
`/api`, the live stream included, to the console backend. A browser reaches
nothing else.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/img/console/containers-dark.svg">
  <img alt="The auth proxy passes identity headers to the console frontend, which proxies the api and the live stream to the console backend." src="assets/img/console/containers-light.svg">
</picture>

What the backend reaches upstream:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/img/console/backend-edges-dark.svg">
  <img alt="The console backend reads the manager's ops stream, state and activity and writes signals and commands to it, reads the Kubernetes API with get, list and watch only, and optionally queries a metrics backend for history." src="assets/img/console/backend-edges-light.svg">
</picture>

The only writes the backend makes go to the manager. It has no write verb on
the Kubernetes API.

### The two workloads

| Object | Name | Owned by |
|---|---|---|
| Frontend Deployment | `agentops-console-frontend` | the chart |
| Frontend Service | `agentops-console` | the chart |
| Backend Deployment and Service | `agentops-console-backend` | the `ChannelAdapter` reconciler, because `spec.port` is set |
| Backend account, Role, RoleBinding | `agentops-console-backend` | the chart |

- **`agentops-console` is the frontend's Service.** It is what an Ingress
  names and what a port-forward targets.
- **The backend's Service admits the frontend alone.** Anything that used to
  target the backend's old name, `agentops-adapter-<console.name>` (retired),
  must target `agentops-console` instead.
- **The backend is named for the console, never for `console.name`.** It is the
  product's own component, so it is not `agentops-adapter-<name>`. The chart
  labels its `ChannelAdapter` `app.kubernetes.io/name: agentops-console` and
  the manager names the workload from that label. The adapter contract does not
  change.
- **The backend is a singleton on `Recreate`.** It holds the ops loop, the
  browser streams and the multiplexed feeds.
- **The frontend is stateless.** `console.frontend.replicas` scales it.

### The identities

The console backend holds **four manager identities in one pod**, and the
frontend holds none.

| Identity | How it arrives | What it buys |
|---|---|---|
| Channel | the reconciler-injected `ADAPTER_TOKEN`, derived. Resource `ChannelAdapter/console` + `Channel/console` | conversations bound to it get a console thread, so the transcript IS the channel rather than a rendering of one |
| Signal | the injected `SIGNAL_ADAPTER_TOKEN`, derived. Resource `SignalAdapter/console` (`servedBy` the ChannelAdapter) + `SignalSource/console` | "start a conversation" and every reply travel the sanctioned lane, a chat signal from a claimed source |
| State read | the channel token, opened by `spec.stateAccess: true` | Conversations and Signals, read through `/state/*` |
| Command | the key `commandToken` of the console `Channel`'s Secret, projected as `AGENTOPS_CRED_CONSOLE_commandToken` | close, reopen, delete, reset-context and read-marking |

The SignalAdapter is **externally served**: it declares
`servedBy: {kind: ChannelAdapter, name: console}`, owns no Deployment, Service
or ServiceAccount, and the ChannelAdapter reconciler injects
`SIGNAL_ADAPTER_TOKEN` into the same pod. Two adapter identities, **one**
backend Deployment.
See [concepts](concepts.md#servedby--two-identities-one-pod).

### The components of the backend

| Component | Directory | Is |
|---|---|---|
| BFF core | `internal/core` | session, identity headers, the module registry and `GET /api/modules`, the live stream, the read-only Kubernetes source, the manager clients and the shared feeds |
| Channel adapter | `internal/channel` | reads `GET /channel/ops/stream?adapter=console`, acknowledges each op once on receipt, posts nothing through the channel contract |
| Signal adapter | `internal/signal` | posts a new conversation or a reply as the console's signal identity, applies no dedup, cooldown or grouping |
| Module component | `modules/<id>` | `overview`, `queues`, `config`, `topology`, `conversations` |

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/img/console/backend-components-dark.svg">
  <img alt="The console frontend sends the api and the live stream to the BFF core, which routes under /api/id to the overview, queues, config, topology and conversations module components." src="assets/img/console/backend-components-light.svg">
</picture>

The drawing leaves out the two adapter components and the cross-module
reads. Those edges are the allowed ones below.

| From | To | Through |
|---|---|---|
| Channel adapter | `conversations` | its `contract` |
| `conversations` | Signal adapter | its `contract` |
| `overview` | `config` | its `contract`, for the problem rollup |
| `topology` | `conversations` | its `contract`, for the conversation counts |
| Channel adapter | Signal adapter | none, and the reverse is refused too |

**A component imports another only through its `contract`.** The two adapter
components never call each other, which is what keeps one process honest in
both roles: an op the channel side renders can never come back as a signal.

The backend owns **no state**. It rebuilds every view from the manager and
from Kubernetes, so a layer named `source` (the readers of and clients for an
upstream system) takes the place of the manager's `store`.

### A module is one directory

```text
platform/console/
  go.mod  package.json             one Go module, one npm workspace root
  Dockerfile.backend               -> agentops-console-backend
  Dockerfile.frontend              -> agentops-console-frontend
  layering.json                    the import table of the backend
  cmd/backend/
  nginx.conf                       the frontend's one server block
  internal/
    core/ channel/ signal/         the BFF core and the two adapter components
    kernel/                        plain data every component shares
  modules/<id>/
    module.go                      the composition entry
    contract/ trigger/ handler/ domain/ source/    the backend component
    ui/                            the UI component, one npm package
  ui/
    sdk/                           the versioned SDK
    shell/                         the shell, the look and the themes
```

A module's two components share a directory and no source. They meet through
the module's HTTP routes, every one of them under `/api/<id>/`.

| Module | Backend routes | Page |
|---|---|---|
| `overview` | `/api/overview/...` | [Overview](#overview) |
| `queues` | `/api/queues/...` | [Queues](#queues) |
| `config` | `/api/config/...` | [Configuration](#configuration) |
| `topology` | `/api/topology/...` | [Topology](#topology) |
| `conversations` | `/api/conversations/...` | [Conversations](#conversations) |

The BFF core answers `/api/login`, `/api/logout`, `/api/session`,
`/api/stream`, `/api/modules` and `/api/icons`.

**A module is optional.** `console.modules.<id>.enabled: false` removes it.

- **A disabled module is never composed.** Its routes do not exist and a
  request to them answers `404` with the error `module_disabled`.
- **Its entry is absent from `GET /api/modules`.** The shell loads a module
  only if that list names it and the build holds its manifest.
- **A listed module with no manifest is skipped.** The browser console names
  the id and the reason.

**A new backend is a new module.** It adds three things.

- Its directory, with a `source` holding the credential for that system.
- Routes under `/api/<id>/`.
- A manifest.

The shell, the BFF core, the nginx config and the other modules do not
change. The browser never reaches such a backend directly.

### The layering check

`layering.json` at the module root is the one table. It is read by the same
import check the manager uses:

```sh
python3 .github/scripts/layering-check.py --root platform/console
```

| Layer | May import |
|---|---|
| `contract` | the kernel |
| `domain` | its own `contract`, the kernel |
| `source` | its own `domain` and `contract`, the BFF core |
| `handler` | its own `domain`, `source` and `contract`, other components' `contract`, the BFF core |
| `trigger` | its own `handler` and `contract`, the BFF core |

A package in no entry fails as `unlisted`, so there is no baseline. The check
reports file, line and rule.

**The Kubernetes source is read-only by construction.** The BFF core hands a
module one type whose method set is `Get`, `List` and `Watch`. A write call
does not compile. The Role is the second lock, not the first.

### The frontend

The frontend is **nginx over the static bundle**, configured by
`platform/console/nginx.conf`. It holds no Go.

| Request | Answer |
|---|---|
| A path that is not an asset and not under `/api` | the entry page |
| A missing path that names a hashed asset | `404`, never the entry page |
| An asset with a content hash in its name | cached for a long time, immutable |
| The entry page and the manifest files | never cached |
| `/api`, the live stream included | proxied to `agentops-console-backend:8080`, unbuffered, never cached |

**One origin, so no CORS.** The browser talks to nginx alone and nginx proxies
`/api` server side. The backend is never exposed by an Ingress.

**It forwards identity headers unchanged.** The four `X-Auth-Request-*`
headers are named in the config and every other request header passes as sent.
It rewrites no identity header. It adds `X-Real-IP`, `X-Forwarded-For` and
`X-Forwarded-Proto`, which keeps the scheme the Ingress reported.

**Its probe has a port of its own.** nginx serves `/healthz` on 8081.

- The page port admits only the release namespace and `consoleFrom`.
- The kubelet is a node, so a probe on the page port was dropped on Cilium.
- The policy admits 8081 with no source, as it does the manager's probe port.

**It resolves the backend once, at start.** The frontend does not start until
Service `agentops-console-backend` exists, and a recreated Service needs a
frontend restart.

The browser side has three packages.

| Package | Holds |
|---|---|
| `ui/sdk` | the tokens and theme context, the look context, the API client for the backend only, the session, the live-update subscription and the manifest types. Versioned |
| `ui/shell` | login, navigation, the router, the look and theme switch, the module registry and the loader |
| `modules/<id>/ui` | the module's pages and its manifest |

**A manifest** carries `id`, `routes`, `nav`, `permissions`, `sdk` and `load`.
The shell calls only `load()`. Today it is a dynamic import and each module is
a lazy chunk, so a later change can fetch one module from another origin
without touching the shell or another module.

**Five rules keep a module extractable.** A check builds each module's UI
alone, with only the SDK and the peers installed, and names the module and the
rule on a failure.

| Rule | Is |
|---|---|
| a | one workspace package per module, the component library, the framework, the router and the query library as peers |
| b | a module imports only the SDK |
| c | self-contained styles, tokens only, no global CSS and no side-effect import |
| d | routes, nav and permissions in the manifest, the shell owns the router |
| e | state and data through the SDK, no store and no connection of its own |

```sh
cd platform/console
npm run check:modules
```

### What the backend fans in

**The console backend fans in six sources** the browser never touches directly:

| Source | From | Why the console owns it |
|---|---|---|
| Conversations and Signals | the manager's [state read surface](contracts.md#the-state-read-surface) (`GET /state/conversations`, `GET /state/signals`, and their two `stream` feeds) | the console holds no Kubernetes RBAC on either kind, and reads them through its own `ChannelAdapter`'s derived token (`spec.stateAccess: true`) instead |
| CR state, every other `agentops.dev` kind | Kubernetes list/watch | RBAC belongs to a ServiceAccount, not a browser token |
| Install facts — Deployments, CronJobs, pods, images, digests, restarts, the node a pod runs on | Kubernetes list/watch | needs a read grant the browser cannot hold |
| Per-hop activity | manager `GET /activity/stream` | one upstream connection multiplexed to N browsers |
| Runtime state — op queues, slots, cooldowns, leader | manager `GET /status` | in-memory only, and exists nowhere else |
| Resolved capabilities | manager `GET /pipelines/{name}/resolved` | authoritative — recomputing it invites disagreement |

**The two state feeds join the same cache the Kubernetes watch feeds the UI
from.** The state feeds carry `put` / `delete` / `bookmark` / `resync` frames.

The console normalizes them into the watch's `ADDED` / `MODIFIED` / `DELETED`.
Nothing downstream of the cache can tell which backend a kind came from.

A `resync` frame on either state stream relists through the plain `GET`,
the same recovery a Kubernetes 410 already triggers.

Plus two write paths, both made by the backend through the manager's signal surface: `POST
/signal/inbound` with `conversationId` (reply) and `POST /signal/inbound`
with neither (originate). The route `/channel/inbound` carried the reply
path before channel-output-only, and is now retired.

A third path, commands, goes through its own surface and its own
credential — see [Commands](#commands) below.

## Look, theme and colour scheme

Three independent choices decide how the console is drawn.

| Level | Decides | Stored under |
|---|---|---|
| Colour scheme | light, dark or system | `agentops-console-theme` |
| Theme | a named set of colour tokens | `agentops-console-palette` |
| Look | the shell's layout only | `agentops-console-look` |

**There is one look, `workspace`.** The registry stays, so a second look is
one registration, and the switcher in the masthead is hidden while only one is
registered. The `classic` look is removed.

| Input | Outcome |
|---|---|
| `console.defaultLook: classic` | the look was removed, so the render succeeds with a warning in `NOTES.txt`. The backend logs one line at start and reports `workspace` |
| `console.defaultLook` with any other unknown name | the render fails and names `workspace` |
| A stored viewer choice of `classic`, or `?look=classic` | skipped as an unregistered look, and a stored one is replaced |

### The theme contract

**A theme is a named token set in a registry, and a module draws with tokens
only.** A new palette reaches every module without editing one.

| Group | Tokens |
|---|---|
| brand | `brand`, `brand-soft`, `brand-strong`, `on-brand` |
| accent | `accent`, `accent-soft`, `on-accent` |
| status | `success`, `warning`, `danger`, `neutral` |
| surfaces | `canvas`, `surface`, `surface-alt` |
| text | `text`, `text-subtle` |
| borders | `border`, `border-strong` |
| code | `code-bg`, `code-comment`, `code-keyword`, `code-name`, `code-number`, `code-string` |
| graph | `edge-idle`, `lane-border`, `lane-fill` |

Each token is the custom property `--ao-<name>`, defined for both colour
schemes. A theme that omits one is refused at registration, naming the theme
and the token.

Resolution order, first match wins:

| Order | Source | Stored? |
|---|---|---|
| 1 | this page load's `?theme=` query parameter | no |
| 2 | the viewer's stored choice | yes |
| 3 | the install's named default (`console.defaultTheme`) | chart value |
| 4 | the build default (`default`) | no |

The look resolves the same way, with `?look=` and `console.defaultLook`.

- **An unregistered name is skipped** at any step.
- **A stored choice naming one is cleared**, so a later install default is not shadowed by a stale value.
- **The session carries the install's defaults** to the browser.

**The status ramp differs in lightness as well as hue**, and no status is
carried by colour alone. A grayscale render separates the four. The default
theme's ramp was adjusted by a small step to meet that.

| Token | Scheme | Before | Now |
|---|---|---|---|
| `warning` | light | `#a86400` | `#c47a00` |
| `neutral` | light | `#6a7178` | `#737b82` |
| `success` | dark | `#55c98a` | `#6fd9a0` |
| `danger` | dark | `#f2708a` | `#e85a78` |

Every other token of the default theme keeps its value.

**Two checks keep a module on the contract.**

- **The module check** fails a literal colour or a custom property defined
  outside the contract (rule c above), naming the file.
- **The theme matrix** renders every registered module under every registered
  theme in both schemes, and renders the status ramp in grayscale.

## How it stays current

One SSE connection, open for the browser's lifetime, and **every event carries
its content**. A view is UPDATED from what arrives, never reloaded because
something arrived.

| Event | Carries | Applied to |
|---|---|---|
| `delta` | the changed object, in the shapes the snapshots serve | the listing, the detail and the conversation page holding it |
| `message` | the message itself | the transcript of the conversation whose thread it names |
| `activity` | the hop | the live timeline |
| `queues` | queue state whole | the Queues page |
| `resync` | nothing — it is an instruction | every view reloads |

A delta is **projected server-side**, by the same functions the snapshot
endpoints use. So an applied row is a row a re-fetch would have produced, and
the browser recomputes nothing.

### A refetch is an exception, and each one has a reason

1. **First load** — the console holds nothing yet.
2. **A resync** — a reconnect, or a reported activity gap, where the client has
   provably missed events and cannot know what.
3. **An explicit action** — closing a batch, marking read, logging in.
4. **A value that decays with TIME** — Overview and Topology show rates and
   ages. A rate is not wrong because something changed, it is wrong because time
   passed, and no event announces that.

**Sending a message is not one of them.** The manager delivers the message back
to this channel, so the bubble arrives on the stream like any other.

The console used to answer its own send by re-reading the whole conversation.
That is the heaviest read on the page, and it asked for what was already on its
way.

**There is no fifth reason.** A timed refresh that exists to observe change does
not survive the test that scans for it.

### Derived views are re-read, not applied

An aggregate over many objects — the install counts, the traffic graph, the
cross-object findings, a Pipeline's resolved capabilities — cannot be
reconstructed from one changed object. Recomputing it in the browser would be a
second implementation of the server's answer.

Those views are **invalidated**, and the key stays stable, so the page on screen
stays on screen while the read lands. Bursts are coalesced into one re-read per
window.

**A view that has painted never returns to a spinner.** That is a test, one case
per page, not a convention.

### What the browser keeps

| Bound | Value | Why |
|---|---|---|
| Eviction of unused data | 5 minutes | a conversation glanced at an hour ago should not still cost memory |
| Freshness on remount | 1 minute | returning to a view loads fresh rather than rendering what was last applied |

**Nothing CORRECTNESS-BEARING is persisted.** No conversation state survives a
closed tab — applied state is replaced wholesale whenever the client may have
missed an event, which is what the resync rule is for.

Three exceptions, each a per-browser preference and neither a fact about any
conversation:

- The navigation's fold state (`shell.ts`).
- The Conversations view's pane widths, inbox collapse and the tree's default
  fold, under `agentops.console.layout`. A root with members starts folded
  for a first-time viewer, and from there follows whatever "Collapse all" /
  "Expand all" was last clicked — applied to every root as it is first seen,
  present at mount or arriving later, so a reload and a live arrival land on
  the same preference. Reads and writes are guarded in `try`/`catch`, so a
  private window or a cleared store falls back to the view's defaults rather
  than breaking it. A stored `showClosed` key from an earlier version is
  read but no longer applied — there is no preference left for it to drive.
- The `/close` confirm dialog's "don't ask again" opt-out, under
  `agentops.console.skipCloseConfirm`. Guarded the same way, so a private
  window or a cleared store simply asks again.

## Pages

### Overview

Versions and image digests, manager health and leader, adapters, runtimes,
capacity — and the section that is the page's actual job: **every non-`True`
condition across every kind**, plus pod-level failure, newest first, each linking
to the object.

Each problem is labelled by where it came from: `reported` (a condition a
reconciler wrote), `pod` (kubelet-reported workload state), or `console check`
(the console's own cross-reference). Those carry different authority and are
never presented as the same thing.

### Queues

The view that separates **queued** from **stalled**. Two queues, kept apart
because they fail differently:

- **Work queue** — conversations waiting for a runtime slot, and inputs waiting
  behind an inflight run (dispatch is strictly serial per conversation). The
  waiting inputs come from the conversation's input queue through `/state`.
- **Delivery queue** — channel ops waiting for an adapter to acknowledge them, and ops
  acknowledged but never reported. This exists in **no Kubernetes object**. Without
  the manager's `/status` it is reported unavailable rather than rendered empty.

The work table shows five conversations a page, with `<` and `>` to move
between pages. A long title is cut to one line with an ellipsis and carries
its full text as a hover tooltip.

Slots held by an idle runtime have no row: a row needs queued input or a run
in flight, so the slot count can exceed the number of rows.

Every row carries an age, and stuck items are flagged with the cause, because
each cause has a different fix:

| Flag | Reading |
|---|---|
| `nothing claiming` | ops queued, no adapter polling — its pod is down |
| `adapter wedged` | claimed and never completed — stuck mid-delivery |
| `at runtime ceiling` | capacity-bound, **not broken** — raise `maxActiveConversations` (conversations) or `maxActiveMembers` (members), or shed load |
| `runtime hung` | inflight far beyond typical — the runtime is hung, not queued |

Cooldowns are shown here too: a suppressed signal lane looks exactly like an idle
one on a graph, and this is where that distinction belongs.

### Configuration

Per-kind inventory with kind-specific columns → detail with conditions, the full
spec, YAML, and inbound references ("used by these 2 pipelines" — the *is it safe
to delete this* answer).

A Pipeline's detail additionally shows its **resolved capabilities**: the
composed tool allowlist, the composition mode, effective toolsets, MCP configs
and servers, and the resolving runtime — fetched from the manager and rendered
verbatim.

**`Signal` rides this same inventory, read-only like every other kind.**

- **The list** shows source, `initiationId`, phase and age. Filterable by
  source and by phase.
- **The detail** renders the full routing record: every claimant's kind,
  name and state, a routed one linked to its conversation, a failed or
  skipped one's reason verbatim.
- **A dropped or failed signal** shows its terminal reason as loudly as its
  phase.

No control mutates a `Signal`. The kind carries no write path, console or
otherwise.

**Every row and detail page wears its object's icon** beside the name — its
own declared one, or its kind's default when it declared none. A
`Conversation`/`Signal` row wears what originated it instead, resolved live.

The console does not recompute composition. A second implementation would
eventually disagree with the one that runs.

Beyond rendering, the page validates **across** objects: dangling refs, sources no
pipeline claims, channels whose adapter is absent, profiles whose runtime does not
exist, `configSchema` violations. Findings are advisory and marked as the
console's own.

**Read-only.** CR editing is out of scope: Pipelines are the wiring, the wiring is
GitOps-managed, and a console that edits them competes with helmfile. There is no
write path to the Kubernetes API anywhere in the module.

### Topology

The install as a network, with live traffic. **Three views of one activity
feed**, each a layer of the architecture with its own node identity.

| View | Nodes | The spine, which cannot be hidden |
|---|---|---|
| **Model** | the declared objects: SignalSources, SignalAdapters, Pipelines, Coordinators, AgentProfiles, AgentCapabilities, AgentRuntimes, MCPToolsets, MCPConfigs, Channels, ChannelAdapters, Conversations | pipelines |
| **Components** | one node per component the repository builds — each adapter, the gateway, the manager, each runtime image, context-sync, egress-proxy, housekeeping — plus the systems outside: models, MCP servers, repositories, the externals an adapter declares, the Kubernetes API | the manager |
| **Infrastructure** | every pod, plus the models, MCP servers, repositories and externals outside the cluster. Nothing from the model is a node | the manager's pod |

`Signal` carries no wiring edge, so it is not a Model node. It is watched
like every other kind and shown on the [Configuration](#configuration)
inventory instead.

**A hop is mapped onto every view.** The hop feed, the content panel and both
replays are identical on all three. One `run.dispatched` moves:

| View | Along |
|---|---|
| Model | the pipeline's runtime edge |
| Components | manager → context-sync → runtime image |
| Infrastructure | the manager's pod → the conversation's pod |

- **Model edges** are `feeds`, `answers`, `runs-on`, `posts`, `served-by`,
  `uses` and `opened`.
  - **The runtime edge runs from the Pipeline**, never from the profile.
  - A runtime's image, harness and vendor are facts in its panel, not nodes.
- **Components folds** model objects into the manager, runtimes into the image
  that runs them, and pods into the component they run. A runtime image in
  three pods is one node carrying `×3`.
- **Infrastructure keeps a pod's pipeline and conversation as attributes** in
  its panel. A conversation pod is one node until **Expand pod**, or a
  double-click, opens it into agent, context-sync and egress-proxy.
  - **Opened, the hops re-route through the sidecars.** The work hop reaches
    the agent through context-sync, and every model and tool call leaves
    through egress-proxy.
  - Collapsing restores the one node.

**A model is known by the calls made to it**, so it is drawn only while its
calls are inside the window. Nothing declares a model ahead of time.

- **An idle model leaves Components and Infrastructure** until it is called
  again.
- **That is the activity-driven design, not a lost node.**

**Model and tool calls are hops too.** A runtime reports its turns and tool
calls with its result, and the manager records them as `model.call` and
`tool.call` (see [contracts](contracts.md#the-activity-contract)).

On Model a call pulses on the route's runtime, or along its MCP config for an
MCP tool.

- **A runtime that reports no turns draws no model hops**, and the panel's
  hop list says nothing crossed.
- **An adapter CR that declares no `externals` draws no sender** beside it.
  See [concepts](concepts.md#interface-metadata-configschema-credentialkeys-externals).

**Health comes from reconciler conditions only** (`Ready`, `Served`, `Wired`),
and from pod phase for pods. The console asserts no health of its own, so the
graph cannot disagree with `kubectl`.

- Unclaimed sources render **detached** with their `Wired=False` reason.
- Dangling refs render as broken edges to placeholder nodes.

#### Layouts

Three layouts, Kiali's, and **each view remembers its own**.

| Layout | Draws | Default on |
|---|---|---|
| **Concentric** | the view's hub at the centre, rings by distance, each node near its inner neighbour | Components |
| **Cola** | a constraint layout with groups kept together | Model, Infrastructure |
| **Dagre** | ranks along the flow, top down or left to right, whichever fits larger | — |

**A compaction pass follows Concentric and Cola.** Members settle inside their
groups, each group packs as one rectangle under a gravity shaped to the canvas,
then positions separate until no two boxes or marks intersect. Dagre is left
alone.

- **The canvas takes the picture's aspect**, so the fit is bound by width.
- **Every graph fits its viewing area and centres in it** when first displayed,
  including one rendered inside a tab that was not the open one. It re-fits
  when the area resizes, and stops once you pan or zoom.
- **A dragged node keeps its place** until the next layout. Positions are not
  remembered across reloads.

#### Boxes are ownership, never kind

| View | Box by | Owner |
|---|---|---|
| Model | **bundle** (default) | the chart bundle that installs the object, from its `helm.sh/chart` label |
| Model | **route** | the one pipeline that reaches the object |
| Infrastructure | **cluster node** (default) | the pod's `spec.nodeName`, with an opened pod a box of its own inside it |
| Components | — | no boxes |

- **Shared substrate stays unboxed.** A runtime two bundles use, or an object
  two routes reach, sits outside every box.
- **No rule positions a box.** It sits where its members' edges put it, and an
  element that belongs to no box is evicted from any it landed in.
- **An external never sits in a cluster node's box.**

#### Traffic

**Every edge with recorded hops carries a continuous stream** whose density
follows its rate in the window.

- **Errors appear in the edge's own proportion.** A fifth of its hops failing
  makes a fifth of its marks error marks, and tones the edge as failing.
- **Unconfirmed delivery is marked distinctly.** An op the manager enqueued but
  no adapter confirmed reads **sent, unconfirmed**, never success. The
  confirmation is matched by the op's id, because the adapter's report crosses
  a different edge from the enqueue.
- **Three kinds of traffic differ in colour and shape.** An edge touching a
  signal adapter or source is a **signal** (violet, square marks), one touching
  a channel or its adapter is a **channel** (teal, round marks), and the rest is
  **agent work** (green, triangular marks). The kind is a property of the
  edge's ends, never of the hop, and the Display panel carries the legend. An
  error is a red diamond in every kind.
- **Every recorded hop is also a PULSE**, larger than the stream, in the
  direction it travelled. A hop with no destination pulses on its node. A pulse
  is clickable.
- **An edge with no hops renders idle**, which is a different statement from
  absent.

The stream is a rendering of the recorded rate, not an event. Nothing animates
because a status field changed.

#### The Display panel

Per view:

- **Its own classes**, listing only what that view can draw. The spine class is
  listed and fixed. On Infrastructure the pod class is hideable, but the
  manager's pod stays.
- **Detail, on Model only.** **Full model** (default) draws every object.
  **Routes only** folds each pipeline's profile, runtime, toolsets, MCP configs
  and conversations into one node, leaving sources, channels and adapters
  around it.
- **Layout and box**, as above.

Shared by every view:

- **Traffic animation** on or off.
- **Idle elements** and **idle edges** shown or hidden. Hidden idle elements
  are counted.
- **Edge labels**: none (default), rate, or latency (p50). An edge with no
  hops shows no label rather than a zero.
- **The time window**: 1, 5 (default), 10 or 30 minutes.

**Selections persist across navigation and reload, per view.** A selection
saved by the old single-view graph is dropped rather than misapplied.

**Hiding is presentation only.** A hidden class still counts toward the
graph's health summary and the overview's problem rollup, and the panel says
when hidden elements include failures.

A filter that could conceal a broken component without saying so is the one
way this view could mislead. So the counts are computed before filtering and
never move because you hid something.

#### Scoping

Three ways to narrow the picture, and **all three count what they put out of
view** and name the classes of any failing element among it.

| Control | Narrows to |
|---|---|
| **Pipelines** selector | the selected routes only. Persisted like the display panel |
| **Scope to route**, from any element's panel or a double-click | that element's route, with a depth control |
| **Find** and **Hide** | find highlights, hide removes, over the view's facts |

**A route is the pipeline and everything it reaches**, down and up, walked
separately and unioned. It never turns around through a shared element.

- **A shared channel is not a shortcut.** Scoping one of two pipelines that
  post to a channel does not reach the other pipeline or its capabilities.
- **A channel adapter's second role is refused.** The console adapter also
  serves the console chat source, and the walk never passes from its served-by
  edge into that source. Entering one role and leaving through the other
  joined every pipeline to every other.
- **A shared runtime image is credited per route.** Its tool calls count along
  the route's own MCP config, never along the image every route shares.
- **Connection runs both ways.** A channel scopes to every pipeline that posts
  to it, not only to its adapter.

**Depth defaults to `All`**, and the control offers only the levels the route
actually has. Past the chosen depth, the elements still connected are counted.
A scope on a hub element still reports as a scope rather than as a reset.

**The scope is not persisted.** Display selections survive reload because they
are a standing preference. A scope is a question asked once, and a page that
reopened narrowed would present a filtered graph as the whole one.

**Reset scope**, or selecting the focused element again, returns the whole
picture.

Find and Hide take terms joined by `and`:

| Term | Matches |
|---|---|
| `healthy`, `!healthy` | health |
| `idle`, `!idle` | hops in the window |
| `detached` | an unclaimed source |
| `kind=`, `name=`, `name~` | class, exact name, name substring |
| `bundle=`, `node=`, `pipeline=` | owner, cluster node, route |
| `rate>`, `rate<` | hops per minute |

An unknown term matches nothing, and the view names it.

#### The panels fold, so the picture can take the screen

**The canvas fits the viewport.** It is sized from where it starts to the
bottom of the window, less the folded History title under it, so the picture
is seen whole with no scrolling.

**The column beside it folds to a strip**, from the chevron at its edge, and
unfolds from the same chevron. Inside it, the Display card and the hop feed
each fold to their title from the chevron in their header.

**The History card under the graph folds the same way**, and stays on the
page as its title.

**A selection always has somewhere to show.** With the column folded, clicking
an element, an edge or a pulse opens its panel beside the canvas. Folding the
column again drops the selection.

**The navigation folds too**, to its icons, from the button at the foot of the
sidebar. Every link keeps its name as a tooltip and for a screen reader, and
the unread count stays on Conversations.

**Folded, the masthead keeps the mark alone**, since its brand column is as
narrow as the strip.

**Every fold is kept across reloads**, the way the display is.

**Every mark's glyph clears its outline.** Each shape states the rectangles its
outline stays out of, in `platform/console/ui/src/graph/shapes.tsx`, and a
test flattens every outline and glyph to hold it.

The cloud shipped once with the globe crossing its bottom line. No fixture
happened to draw an external system, so no screenshot showed it.

**An unrouted edge bows around the marks between its ends.** A quadratic's bow
is chosen per edge, and to the side that clears more of them.

**Every domain-entity kind wears its icon, wherever it is named.** In the
graph, an object's own declared icon is drawn in its mark — a Pipeline's,
Coordinator's, SignalSource's, own `spec.icon` — in place of the retired
per-class glyph the graph used to draw.

**A Components or Infrastructure node naming one domain object wears that
object's resolved icon too**, not a second glyph set of its own — the same
lookup the Model view's mark uses, cross-referenced by id.

Everywhere else the name is drawn, the icon sits beside it:

- the Configuration list and detail, the crumb and a reference chip
- a conversation's chips and a queue row — a Conversation's own avatar wears
  its originating Pipeline's or Coordinator's resolved icon, live
- the topology's panels, its routes chip and its pipeline selector

One lookup (`useEntityIcon`) serves them all, so no mention draws a
different icon from the next, and nothing resolves a default of its own.

| Reference | Drawn as |
|---|---|
| the built-in `aops:` set | a path |
| a URL, or a named set | an image |
| an emoji | text |
| nothing declared | the kind's own default — never blank, and never the retired class glyph |
| a declared image that fails to load | the kind default, the same floor |
| an `aops:` name the built-in set does not hold | the kind default, the same floor |

#### What crossed: the hop feed and the content panel

**The hop feed lists recent hops**, the same on every view, with the
conversations active in the window beneath it. An edge's panel lists the hops
that crossed it in the window, with its rate, errors and p50/max latency.

**A pulse, a feed row or an edge-history row opens the hop**: its kind, path,
status, latency, and what it carried.

| Hop | What it carried |
|---|---|
| a signal | its title and labels |
| an input | its text |
| a work unit | its tools and context handle |
| a run's completion | its exit and result |
| an op | its message type and body |
| an adapter report | its delivery report |
| `model.call` | model, tokens in and out, cache reads, stop reason |
| `tool.call` | tool, target server, duration, result size |

**Content is joined from its durable home.** The event carries ids and a
bounded `data` map, never content.

- **The input text, the run's result and the op's message** are read from the
  conversation's status by conversation, run, op and input id.
- **What is shown is what the cluster recorded**, never an excerpt the event
  carried.

#### Replay

**Window replay** replays a past window on any view, in Kiali's shape.

1. Press **Replay** and choose the interval: 1, 5, 10 or 30 minutes.
2. The window is cut into **ten-second frames**. The slider selects one, and
   the bar shows its time and index.
3. **Play** advances at one of three speeds: slow, medium or fast, one frame a
   second at fast. Pause keeps the frame.

In a frame the graph shows the rates of the minute ending at that frame, and
that frame's hops pulse. **Live** returns without a reload.

**The replay is bounded by the activity buffer.** A window reaching past what
the buffer holds says how much of its start is not held, rather than drawing
those minutes as quiet.

**Conversation replay** steps one conversation's latest run, hop by hop, on
any view.

- **Opened from** its node, its pod, any of its hops, or the list of
  conversations active in the window.
- **Each hop shows its offset** from the first and its latency. So a runtime
  that took thirty seconds to start shows it on the pod-start hop.
- **Step, play, or choose a hop.** Play compresses the real gaps, so a long
  gap reads as long without reading as forever.
- **Everything off the conversation's route is dimmed**, and the panel shows
  what the current hop carried.
- **Back to live** restores the view with the display selections untouched.

#### Time windows

Windows are bounded by the manager's in-memory activity buffer (~15 minutes
under load). Longer ranges come from a metrics backend when one is configured
(`console.metrics.url`), rendered as clearly labelled **aggregates** — rates,
percentiles, depths, no per-item identity.

With none configured, long windows are reported unavailable rather than drawn
empty. An empty chart claims "there was no traffic", which the console cannot
honestly say about a window it never had data for.

#### Gaps in recorded activity

The buffer is in memory, so its history ends two ways: it wraps, or the manager
restarts and begins its sequence again at 1.

Either way the manager answers an unservable cursor with a **resync**, and the
console records that as an `activity.gap` marker at the point it happened — not
just as a counter.

The Topology page carries a banner and the Overview's telemetry card names the
time before which nothing is available.

The gap rides on the **stream health** (`stream.lastGap`), which every view
already reads, rather than only on the live event stream.

That is deliberate: the reader who matters is usually the one who opens the
console *after* something went wrong, and a live-only signal is invisible to
exactly that person.

That is the whole reason it exists: a stretch with no recorded hops and a
stretch in which nothing happened look identical, and only one of them means the
system was idle. Edge rates spanning a gap under-report and say so.

#### The `live` chip, and who owns reconnection

The masthead chip reports the browser's own stream to the console. **The SPA
reconnects it, not the browser.**

`EventSource` retries a dropped connection by itself, but on an HTTP error — a
502 while the console pod rolls, a 401 once the session expires — it sets
`readyState` to `CLOSED` and gives up permanently.

Nothing reopened it, so the chip read `stream disconnected` and the graph stayed
frozen until the page was reloaded. The client now reopens with backoff (1s
doubling to 30s), leaves genuine transport blips to the browser, and stops on
unmount.

A chip that only tells the truth after a reload is the same failure this surface
exists to prevent, one layer up: a viewer that cannot tell "the link died" from
"the system is idle".

Everything else is unaffected, because everything else is read from Kubernetes.
Conversations, topology, configuration and run history come back complete after
any restart.

Only the per-hop timeline has a hole in it. The console persists nothing and
needs no volume, since its config cache rebuilds by list→watch and its activity
index by cursor replay.

### Conversations

**One view, not a table plus a separate detail.** Both `/conversations` and
`/conversations/:name` render the same layout, and opening a row switches the
thread pane in place — there is no navigation away from the list.

| Column | Shows |
|---|---|
| Icon rail | the app's own sidebar, collapsed to icons on this view |
| Inbox | scopes, in this order: Open, Working, Mine, Errored, then every Ready Pipeline and Coordinator, then Closed — every badge an unread-root count, see [Unread](#unread) |
| List | the rows in the active scope, as a coordination tree by default |
| Thread pane | the open conversation |

Two `Splitter`s resize the inbox and list columns: drag, double-click to
reset, or `←`/`→` in 16px steps with `Enter` as the keyboard reset. Minimum
widths are 200px (inbox), 280px (list) and 480px (thread pane).

The inbox collapses to an icon strip with badges. These widths and the
collapse state are the one conversation-adjacent thing the browser keeps —
see [What the browser keeps](#what-the-browser-keeps).

**Below 900px the view shows one column at a time** — list or thread pane —
instead of shrinking all four past legibility.

**Keyboard**: `↑`/`↓` moves the selection in the list, `Enter` opens it,
`⌘`/`Ctrl`-click adds to a multi-selection, `Esc` clears selection mode.

Server-side filtering (phase, pipeline, profile, channel, errored, unread,
search) backs every scope, with pagination in pages of 50 rows. An event
storm makes thousands, and shipping them all so the browser can hide most is
how a viewer becomes an API-server problem.

#### The coordination tree

A root — a Coordinator's own conversation, or one with no `causedBy` — and
every conversation it caused, at any depth, render as one group. Depth
follows `causedBy.parent` from the snapshot the list already holds.

A root carries a caret, its member count, its turn and deadline from its own
`status.budget`. Flattening the list restores the server's own newest-first
ordering, one conversation per row.

A member reached whose parent the snapshot does not hold renders at the top
level with a marker, never dropped.

**A member carries no conversation-level actions of its own** — mark
read/unread, reopen, close, delete — because it holds no channel binding. Its
row menu offers only *Open in new tab*, *Copy link* and *Open incident*.

**A member also carries no selection control.** Only a root renders a
checkbox, "Select all" picks roots only, and every count the selection bar
or a dialog shows is a count of selected roots.

Opened directly, its thread pane shows its own run history read-only, with a
link back to the incident.

#### The thread pane

**Transcript** is the default view, with a composer. Conversations the
console started are joined automatically. For ones another source started,
the composer is live when the console channel holds a thread.

When it does not, the tab explains why and shows the exact patch — the
console never edits a Pipeline, showing the edit is the answer.

The transcript is a **cache of the conversation's durable record**, never its
only copy. Every read merges the live buffer with `status.runs[]` — the
messages each run consumed AND its result, in time order.

Run events interleave with the messages, folded per run, with a gap marker
over the activity between them. A reload or a console restart rebuilds the
whole thread this way, starting at the message that opened it.

Only acks and notices are lost, rendered as a presence row rather than a
bubble while they last.

**While a run works, its live trace streams inline** above the status
line. It ports the manager's `GET /channel/trace/stream` (see
[the channel adapter contract](contracts/channel-adapter.md)).

- Thinking, tool calls and the reply text appear as the runtime produces
  them.
- A tool call draws as a card: running, then done or failed, output
  collapsed past four lines with an expand toggle.
- Everything is sent. A **Full** / **Tools** / **Off** switch in the
  header, plus **Hide thinking**, only filter the view, saved in this
  browser.
- A dropped sequence number shows as a gap, never repaired.

None of it is the conversation's durable record. It lives only in the
open tab, for the life of that run. A reload starts seeing new events
from wherever the stream resumes.

**A signal's card draws its severity when the message carries one.** A
small tinted mark, tied to the theme's existing danger/warning/neutral
tones (`critical`/`error`/`warning`/`info`).

A card whose message carries none renders exactly as it did before this
existed. It survives a console restart the same way the card's label
table already does.

A new-messages divider sits above the first uncounted message. Opening
scrolls to it, and the view autoscrolls only while already at the bottom,
with a jump pill showing the count otherwise.

A message typed here is shown at once and **confirmed** by the copy the
manager delivers back. The console declares `echoesOwnMessages: false`, so
it receives its own users' messages like any other destination.

It matches the confirmation to the pending bubble by the input it names,
never by comparing text.

**Quick chips** open a new conversation prefilled with `/<pipeline> ` or
`/<coordinator> ` (start chips, from the vocabulary), or send a thread or
choice chip's text directly. Absent when the write gate is off.

The secondary views **replace the transcript in place**, same pane, a toggle
row above it:

- **Runs** — `status.runs[]` with status, exit code, result and the messages
  each run consumed, plus the bindings the conversation materialized and its
  runtime pod. Each run also carries its own `turns`/`toolCalls`, the console
  API's DERIVED view of that run's `model.call`/`tool.call` activity hops
  (see [the activity contract](contracts.md#the-activity-contract)) — the
  manager itself writes neither field to the Conversation.
- **Graph** — the install's topology, **opened on this conversation's
  replay**, with every element its run did not touch dimmed. The three views,
  the hop feed and the content panel are the Topology page's own.
  - **A re-wire is reported, never hidden.** A Conversation snapshots the
    bindings it materialized. When they differ from the Pipeline's current
    wiring, the tab names each difference above the graph, because the graph
    draws the current wiring.
- **Sequence** — a waterfall over the same hops, in time order, with per-hop
  latency. This is where "why did that take 40 seconds" gets answered, and it
  is the view a graph cannot replace.
- **YAML** — the Conversation object.

**On a Coordinator's root**, the transcript is instead an incident timeline:
invocation lines, result cards linking each member's own transcript, nested
cards for a member that is itself coordinating, and (once it happens) the
escalation divider at `status.escalatedAt`.

A root's composer is live from creation, unconditionally. It does not wait for
the agent to escalate.

### Unread

**The count is messages, not lateness.** A conversation's `unreadCount` is
the counted messages — `signal`, `agent`, `relay` — newer than the reader's
watermark. Acks, notices, listings, refusals and run events never count, and
a phase change is not a message at all.

Neither does a coordinator's reply to a causedBy member's report alone —
real content, delivered like any other answer, but internal to the
coordination loop, never new for a person.

The source is `status.runs[]` — a run's inputs and its result — merged with
the live buffer for a message not yet recorded. A member conversation has no
console thread and so no count of its own.

Its result arrives on its root as an input, and is counted there instead.

**Open replaced All.** It is the default scope and lists every non-closed
root, read or not — its own list is bigger than its own badge, since opening
it shows the inbox, not only what is unread.

**Every badge is an unread-root count**, Open's and Closed's included:

| Scope | Counted when |
|---|---|
| Open, and the navigation rail's badge (`unreadTotal`) | `unread ∧ phase≠Closed` |
| Working, Mine, Errored, each Pipeline or Coordinator | its own predicate `∧ unread ∧ phase≠Closed` |
| Closed | `unread ∧ phase=Closed` |

That is what made the dedicated Unread scope redundant: every category
already carries its own unread count one level down. The [counter
reference](#counter-reference) has the full table, this row included.

An invoked member never counts, on any scope. It binds no console thread and
no action of its own — the tree under its root is the only way to reach it.

A Coordinator's own root conversations are reached through ITS scope, same as
any pipeline's. There is no separate "Incidents" scope.

**One rule excludes a closed row, with no preference that moves it.** Every
list but Closed's own drops a `phase=Closed` row. Closed's own list is the
mirror image, showing only `phase=Closed` rows.

The same rule bounds the badges. A scope's count is never inflated by a row
its own list would not show.

**The navigation rail's badge is Open's own count, read twice.**
`unreadTotal` and `scopes.open` are the same number, computed once.

Opening a conversation reports it read, at `max(the newest counted message's
time, status.lastActivity)` — the second term keeps the report monotone
across a dispatch that stamped `lastActivity` after the answer. **Mark
read** over a selection clears a batch of them the same way.

**Read is per PERSON where the console can tell people apart, and per console
otherwise.** Which install you have depends on one thing — whether a request
arrives with a forwarded identity:

| Authentication | Who a "reader" is | Effect |
|---|---|---|
| A proxy forwards an identity (oauth2-proxy et al.) | each person | your badge is yours — a colleague reading does not clear it |
| The shared UI token | everyone, as one reader | whoever reads clears it for all holders — there is one credential and no person behind it |
| No reader salt projected | everyone, as one reader | per-channel marks, exactly as before this existed |

Reading a conversation in Telegram never clears it here, and reading it here
never clears it there — that part is per channel in every install.

**No identity is stored.** The console hashes the resolved identity with a salt
projected as a channel credential and sends only that opaque key. The manager
stores it verbatim and can neither reverse it nor tell whose it is.

So a conversation records that N people read it and when, and never who.

The salt is generated on install, and added on the first upgrade that finds the
Secret without one. **Don't rotate it casually** — a new salt orphans every
stored key and silently resets everyone to the channel-wide mark.

**Starting a conversation marks it read for you** — and for nobody else.

The opaque key travels with the chat signal, and the manager stamps that
reader's watermark the moment it creates their thread. Without it a conversation
you had just typed came straight back as unread, before an answer could exist.

The rest of what it does, and why:

- **Only conversations the console holds a thread on.** An *observed* one is
  never unread: the console has no watermark on it and no standing to call it
  new. Same reach boundary as closing, and a batch naming one comes back
  `skipped` with the same fix.
- **The browser never invents a timestamp.** A read is reported with the
  watermark the server read off the conversation's own state, and nothing is
  sent when it would not advance. The manager clamps and enforces monotonicity
  on top of that, so a stale page cannot un-read a thread.
- **The batch is bounded at 50**, the list page size, enforced by the server —
  the selection is over the rows on screen, and there is no "mark everything
  matching the filter", for the reason there is no close-everything.
- **It is authenticated and attributed, but NOT behind the write gate.**
  `console.write.enabled` makes the console a strict viewer by removing its
  ability to instruct an agent or start work. A read watermark does neither. A
  read-only console still selects rows and marks them read — one that could show
  a backlog and never clear it would be broken in the way the unread mark exists
  to fix.

**Mark unread** reclaims a conversation. It is a reader-scoped REWIND on the
same read verb, never a client-side flag: the console sends the newest
counted message's time minus one nanosecond, so exactly that message counts
again.

- **Named-reader only.** There is no per-reader entry to rewind under a
  shared token or with no salt projected, so the row menu offers it only
  where the console can tell readers apart (above).
- **It never touches the channel-wide mark.** Rewinding your own watermark
  cannot un-read a thread for anyone else.
- **It is the one exception to monotonic.** Every other report only ever
  advances a watermark — see [the rewind
  rule](contracts.md#the-conversation-commands-contract).
- **Bounded at 50 and attributed exactly like mark read.**

Threads bound before this existed are treated as **read** — see the backfill
rule in [concepts](concepts.md#read-state-per-thread). Right after the upgrade
the list is therefore quiet, and fills as new activity arrives.

### Closing a batch

Select rows and press **Close selected**. The confirmation names the count of
selected roots, how many of them are working, and that the conversation stays
and **can be reopened** — closing is reversible.

**It is `POST /command/conversations/{name}/close`, fanned out** — the
command surface's own close, the same verb a typed `/close` performs, no
longer the typed text itself. See [Commands](#commands) below for the
surface this and the console's other three single-conversation writes now
share.

The manager posts the farewell to every bound thread, archives them and
moves the conversation to phase `Closed` — inert, but intact.

The runtime pod and the MCP ConfigMap go, the freed slot admits a waiting
conversation, and the conversation's recorded answers, context handle and
workspace all stay.

There is exactly one implementation of closing, so a batch cannot drift from a
typed close.

What that costs, and why each cost is the right one:

- **The console still limits itself to the threads it holds.** The
  command surface's own reach is the credential alone, with no channel
  check — but this view still refuses a conversation with no console
  thread, `skipped` with the fix: add the console channel to that
  conversation's pipeline `channels[]`. This is the joined/observed
  distinction made visible, not a permission gap.
- **Working conversations are left alone** unless the confirmation's
  *include working — abandons in-progress runs* toggle is turned on. The phase is
  read server-side from the conversation's own state. Nothing the browser asserts
  decides it.
- **The result is per conversation** — closed / skipped / failed with a reason
  for anything not closed. A mixed batch is a successful request. "12 of 15
  closed" is the honest summary and a single verdict cannot carry the reasons.
- **The batch is bounded at 50**, the list page size, enforced by the server. The
  selection is over the rows on screen: there is no "close everything matching
  the filter", because a mis-set filter would then close far more than was ever
  visible.
- **A closed conversation shows as `Closed`, not as an absence.** It stays in the
  list, keeps its answers, costs no runtime pod and no capacity, and offers
  **Reopen**. A conversation held by its finalizer on its way out shows as
  `closing` instead and cannot be re-selected.
- **It is a write**: authentication, the install-wide write gate
  (`console.write.enabled`) and a forwarded identity all apply, and each close is
  logged against the identity that ordered it. A read-only console renders no
  close action, and refuses the request if one is made anyway.
- **It also needs the command credential.** With none projected yet, every
  attempt comes back `skipped` rather than erroring — see
  [Commands](#commands).

**Closing cascades to every live descendant.** `/close` on a root closes
every conversation it caused, recursively, in the manager — not a second
request the console makes.

The confirmation names the member count the cascade will also reach, and how
many of those members are working, on its own line — never folded into the
title or the root count.

**A member cannot be selected, so this view never names one directly.** No
row renders a checkbox for one, and its own row menu offers no close action.

The manager's own `causedBy.parent` guard refuses a member named any other
way — the same refusal the UI already prevents by never offering one.

### Reopening one

A `Closed` row offers **Reopen**. It goes back to `Idle` with its wiring, its
recorded runs and its context handle exactly as they were.

**Reopen never cascades, unlike close and delete.** It acts on exactly the
one named conversation, and a member's row menu never offers it — the same
reach rule that leaves a member with no close or delete action of its own.

The materialized refs are not re-resolved, so a Pipeline edit made in the
meantime does not leak into a conversation that already exists.

Under `contextStorage: volume` the agent resumes with its workspace. Under
`none` it answers fresh and says so.

Threads come back through an ordinary `ensure-topic` carrying the archived
thread id as a hint: Telegram un-archives and you continue in the same topic, an
adapter whose transport cannot opens a fresh one.

A reopen whose profile or channel no longer exists fails and **names the missing
object** rather than producing a conversation that looks alive and can never
dispatch.

**There is no bulk reopen, deliberately.** Reopening re-materialises threads on
every bound channel, so a batch of them would announce itself on surfaces nobody
is watching. It is a decision about one conversation.

### Deleting a batch

Select closed rows and press **Delete selected**. This is the irreversible half
of the lifecycle, and the confirmation says what goes: **the recorded answers**,
which are the only durable copy of what the agent said, and **the workspace on
disk**.

The title counts selected roots, same as closing. A member the cascade also
reaches is named on its own line, separate from that count.

- **Only `Closed` conversations are candidates.** A live one named in a batch
  anyway comes back `skipped` with *close it first* — never closed on the way
  through. One call doing the irreversible thing to a conversation that was
  still working, behind a confirmation that named only the delete, is exactly
  what the two-step prevents.
- **Everything else mirrors closing**: the same 50-name bound enforced
  server-side, the same explicit selection over rows on screen, the same
  per-item outcomes (`deleted` / `skipped` / `failed`) with reasons, and the
  same write gate, identity and logging.

**Deleting cascades to every already-closed descendant**, the same way
closing does, and for the same reason: a member holds no channel of its
own, so the console has no way to reach it directly.

A member cannot be selected, exactly as for closing, so this view never
names one directly. Every descendant is already `Closed` by the time its
root is, so none is ever turned away as not-yet-closed.

**Delete and reopen are manager verbs the console calls**, not Kubernetes
writes — the console still has no write path to the API.

Their reach is now the **command credential alone** — `POST
/command/conversations/{name}/delete` and `.../reopen`, read off nothing the
request supplies and checking no channel binding. See
[Commands](#commands).

That credential is what stands in for the binding a thread used to prove:
a `Closed` conversation's thread is already archived, so the console
cannot act through it the way the thread-bound verbs this change retired
once required.

Disk is **not** reclaimed by deleting. The conversation's workspace directory
and session transcripts become orphans, and the opt-in housekeeping CronJob
removes them on its next run — see
[concepts](concepts.md#what-reclaims-what-and-why-the-manager-cannot).

### Commands

Close, reopen, delete, reset-context and the read-mark batch all go
through one surface now — [the conversation commands
contract](contracts.md#the-conversation-commands-contract) — instead of
the retired `/channel/*` verbs each used before.

**The console holds a copy of the command credential, never the
original.** The chart projects it from the manager's own `commandAuth`
Secret into a key of the console's existing Secret, the same way every
other console-specific credential reaches this pod.

A reconciler-owned workload can only ever receive a credential this
way — never a direct Secret projection of its own.

**That copy can arrive after the console does.** One connected upgrade
separates installing `commandAuth` from the console's own next render, so
"no command credential yet" is a normal, reportable state, never an error.

| With the credential | Without it |
|---|---|
| Close, reopen, delete, reset-context and read-marking all work, each sent with the identity forwarded to the console as `actor` | Reads are unaffected. Every command action is **unavailable**, not erroring — omitted from the row menu and selection bar rather than shown and refused |

`GET /api/session` reports `canCommand`, and the UI reads only that field.
Nothing renders a disabled button waiting on a credential it cannot see.

**Every command still needs a forwarded identity.** `actor` is required on
the manager's side, refused `400` when missing, so a write with none to
attribute it to is refused before it reaches `/command/*` at all — the
same `X-Forwarded-Email`/`X-Auth-Request-User` check every other console
write already makes.

## Counter reference

Every counter the console shows for conversations, in one table. **root** is
a conversation with `causedBy.parent = ""`. **unread** is `unreadCount > 0`.

| Counter | Where shown | Formula |
|---|---|---|
| Row unread badge (`unreadCount`) | Conversation row | Messages with `kind ∈ {signal, agent, relay}`, not `InternalRound`, `at > readAt`. Console thread only, 0 if not joined. |
| Open | Inbox | Roots with `phase≠Closed ∧ unread`. |
| Nav-rail badge (`unreadTotal`) | Navigation | Roots with `phase≠Closed ∧ unread` — the same number as Open. |
| Working | Inbox | Roots with `phase=Working ∧ unread`. |
| Mine | Inbox | Roots with `mine ∧ phase≠Closed ∧ unread`. |
| Errored | Inbox | Roots with `lastRun.status≠succeeded ∧ phase≠Closed ∧ unread`. |
| Pipeline / Coordinator | Inbox | Roots with `(pipeline=X ∨ coordinator=X) ∧ phase≠Closed ∧ unread`. |
| Closed | Inbox | Roots with `phase=Closed ∧ unread`. |
| Run count | Closed row snippet | `len(status.runs)` |
| Age | Row | `now − (lastActivity ∥ created)`, floored at 0. |
| Member count | Tree row | `len(descendantsOf(items, name))` |
| N selected | Selection bar | `count(selected roots)`. A member is never selectable. |
| Close (n) / Delete (n) | Selection bar buttons | `n = count(selected roots)` |
| Close dialog title | Close dialog | `count(selected roots)` |
| Delete dialog title | Delete dialog | `count(selected roots)` |
| Member line | Close and delete dialogs | `Σ over selected roots of len(descendantsOf(items, root))`. Its own line, never folded into the title. |
| Working warning | Close dialog | `count(selected roots with phase=Working)`. The member line also names working members. |
| N closed / skipped / failed | Close result | Per-root server outcomes. |
| N deleted / skipped / failed | Delete result | Per-root server outcomes. |
| Select all | List header | Every root on the page not already closing or being deleted. |
| Mark read / unread: marked / skipped / failed | Result of mark read or unread | Count of per-root outcomes. |
| Mark read sets | Read watermark | `max(newestCounted.at, lastActivity)` → `unreadCount=0` |
| Mark unread sets | Read watermark | `newestCounted.at − 1ns` → `unreadCount=1` |
| "New messages" divider | Thread | Placed before the first counted message with `at > readAt`. |
| "↓ N new messages" | Thread | +1 each time the body-message count grows while scrolled up and no divider is shown. |
| Body message count | Thread | `count(messages where kind ≠ ack)` |
| "N events" | Run event group | `group.events.length` (shown if greater than 1). |
| "new" tag | List row | Name not in the previous snapshot for the same scope. Clears after 4s. |
| Agents invoked | Coordinator budget | `agentsInvoked of maxAgents` (or just `agentsInvoked` if no max). |
| Turns (budget) | Coordinator budget | `turns of maxTurns` (or just `turns` if no max). |
| Turns table title | Run detail | `len(turns)` model calls. |
| Tool calls table title | Run detail | `len(toolCalls)` |
| Fresh tokens | Run turn | `tokensIn − cacheRead − cacheCreation`, shown as "—" if `tokensIn` is absent. |
| Work row queued | Queues | the count of queued inputs `/state` serves for the conversation |
| Inflight age | Queues | `now − inflight.dispatchedAt`, stuck if > 15 min. |
| Capacity in use / max / waiting | Queues | From the manager's `/status` `runtimeSlots`. |
| Delivery queued / claimed | Queues | Per adapter, from `/status`. |
| Delivery stuck | Queues | `adapter-wedged` if `claimed>0 ∧ oldestClaimed>2m`. Otherwise `nothing-claiming` if `queued>0 ∧ oldestQueued>2m`. |
| Edge Events | Topology | Count of hops on the edge within the window. |
| Edge Errors | Topology | Count of those hops with `status=error`. |
| Edge Rate/min | Topology | `Events / window.minutes` |
| Edge p50 | Topology | `sorted(latencies)[len/2]`, using only hops with latency > 0. |
| Edge max | Topology | `max(latencies)` |
| Problems (N) | Overview | Non-True conditions across all kinds, plus pod failures and console-derived findings. |
| Workload restarts | Overview | `Σ restartCount` over containers of pods named `<deployment>-*`. |
| Adapter "serves" | Overview | Count of Channels or SignalSources whose `spec.adapter` equals this adapter's name. |

## Starting a conversation

**The console originates the way everything else does: by emitting a chat signal
from a claimed `SignalSource`.** There is no pipeline-addressed endpoint to use
instead — the manager exposes none, and this is why it needs none.

Four things fall out of that:

1. The origination invariant holds literally — no side door to defend.
2. **Who answers is declared, not chosen by the caller.** Naming a pipeline in a
   request body would let the caller pick the agent. With a wired source, the
   wiring decides, which is the rule's actual point. The console cannot reach an
   agent no wiring points at — addressing one by name reaches only what is
   already declared Ready.
3. **Origination becomes visible traffic.** A conversation conjured by a direct
   call materializes from nowhere, leaving a hole in the graph exactly where the
   operator acted. A console source is a node with an edge: pressing "start"
   lights up the graph the console is showing.
4. **Self-started conversations join themselves** — the claiming pipeline's
   channel set includes the console Channel, so the result already has a console
   thread. No pipeline edit, no copy-paste patch.

**It requires a claim** — which a bundle that ships a route now makes for you.

Where the Kubernetes bundle renders its route, that route claims the console source and
binds the console as a channel, so a turnkey install can start a conversation in
the console with no wiring step.

The names come from `global.agentops.console`, and the render fails if they
disagree with the console's own (see [the Kubernetes integration](integrations/kubernetes.md)).

Nothing else claims it for you. Wiring names a profile, sources and channels
from different bundles, so only the installer sees all of it.

Until a Ready Pipeline claims the console source it sits at `Wired=False`, the
picker is unavailable, and the UI shows that reason with the patch:

```sh
kubectl patch pipeline <name> --type=json \
  -p '[{"op":"add","path":"/spec/signalSourceRefs/-","value":{"name":"console"}}]'
```

A source is **shareable**: several Pipelines may list the console source, and
all of them stay Ready and addressable.

What you can start is still exactly what is wired — the picker is a rendering of
the topology, not a free-text field that can name something no wiring
supports.

### Addressing an agent

With ONE Pipeline serving the console source, an unaddressed task goes to it and
nothing needs saying. With SEVERAL, an unaddressed task is **refused** rather
than handed to an arbitrary one, and the way to reach a specific agent is to
address it: `/<pipeline> <task>`.

The composer offers them. Typing `/` at the start of the task lists the Ready
Pipelines with their answering profile, narrows as you keep typing, and inserts
`/<name> ` with the cursor after it.

Arrow keys move, Enter or Tab picks, Escape dismisses without sending. A surface
with nothing addressable shows no menu rather than an empty one.

The listing is served by `GET /api/vocabulary`, projected from the manager's own
`GET /channel/vocabulary` — **no new RBAC and no CRD field.**

The console *can* read Pipelines and fetches the manager's list anyway. This
typeahead and a chat transport's command menu answer the same question, and two
derivations of one fact drift.

If the manager is unreachable the console falls back to its own Pipeline view. A
composer with no listing is worse than one built from a second source.

It is Ready-filtered for the same reason `/pipelines` is: an unready Pipeline
names wiring that does not resolve, so offering it would invite a request
nothing can serve.

Entries carry a **position**. The composer that starts a conversation offers
`general` entries. The reply box inside a conversation offers `thread` ones —
`/exit` and `/close` — and never a Pipeline.

The listing is advisory — an addressed message to a Pipeline that has since gone
is already answered with "unknown pipeline". `/pipelines` remains the fallback
wherever a client cannot present a menu.

## Trust boundary

Requirements the console meets make it a control plane, not a viewer: it can
instruct an agent that, on a route naming an acting account, may delete pods, scale
workloads and cordon nodes.

- **The token is the boundary**, generated per install. Whoever holds it can read
  every CR the console's ServiceAccount can read — including conversation
  payloads: alert bodies, agent results — and can instruct any joined agent.
- **An unconfigured token authorizes nobody**, and is indistinguishable from a
  wrong one. "No token set" must never read as "no authentication required".
- **`ClusterIP`, no Ingress by default.** Reaching it means a port-forward to
  `svc/agentops-console`, the frontend's Service, or a deliberate decision.
- **Exposing it takes two things, not one.** The token is sent as a request
  header on every call, so an Ingress without TLS puts it on the wire in clear
  text, and TLS alone still leaves a single shared secret as the only gate.
  - **TLS** — name a certificate (`console.ingress.tls.secretName`) or let
    cert-manager issue one (`console.ingress.tls.clusterIssuer`, which also
    derives the Secret name). The chart cannot see what sits in front of it, so
    an install terminating TLS upstream at a load balancer or in a mesh is
    correct and the post-install warning can be ignored — but it warns, because
    the alternative is exposing the token silently.
  - **A forward-auth proxy** — oauth2-proxy against your OIDC provider is the
    usual one. When a trusted identity header is present the console records it.
    When it is absent it records `token`, so an install without a proxy has an
    audit trail that names nobody. Once one is in place you can stop
    authenticating twice — see below.
- **Root of a hostname only.** The SPA is built with an
  absolute asset base, so it emits `/assets/...` URLs and cannot be served under
  a sub-path — that configuration routes correctly and then renders a blank
  page. `console.ingress.path` exists and is validated rather than quietly
  accepted: a non-root value fails the render. Give the console its own hostname
  or subdomain.
- **Every write is logged with the resolved identity** — who started what, and who
  said what to an agent.
- **`console.write.enabled: false`** makes it a strict viewer: the composer and the
  new-conversation action disappear, and both endpoints refuse server-side. The UI
  hiding a button is presentation. The server refuses regardless.

What it **cannot** do: write anything to the Kubernetes API. Its Role carries no
write verb, and no write path exists in the module.

### One edge per identity

Each edge of the console carries one kind of traffic, under one identity.

| Edge | Carries | Admitted by |
|---|---|---|
| Ingress or proxy to the frontend | browser traffic with identity headers | the frontend's policy: the release namespace and `networkPolicy.consoleFrom` |
| Frontend to backend | `/api` and the live stream | the backend's policy: the frontend pods and nothing else |
| Backend to manager | the ops stream and acknowledgements, state reads, the activity stream, signals, commands | the manager's existing rule for pods labelled `app.kubernetes.io/name: agentops-adapter` |
| Backend to the Kubernetes API | `get`, `list`, `watch` | the Role below |

- **The two policies render with `global.agentops.networkPolicy.enabled`**,
  which is off by default. Without it nothing restricts who reaches the
  backend, and the residual risk below applies in full.
- **The frontend holds nothing.** It runs as the release's floor account, bound
  to nothing, with no ServiceAccount token mounted and no Secret.
- **The manager does not admit the frontend.** It never needs the manager.
- **Policies restrict ingress only.** Egress is outside them.
- **The backend's policy selects `agentops.dev/adapter: <console.name>`**, the
  label the reconciler sets. It is built from `console.name`, never from
  `console.channelName`.

**The residual risk is a forged header.** The backend believes the identity
headers because its policy admits the frontend alone.

- **Where policies are off or not enforced**, a stray pod could send the
  backend a forged header and be recorded as a person. That is the default
  install.
- **It is not new.** Any pod could reach the console in such a cluster before
  the split too.
- **A shared secret is not available.** The frontend holds no token.

### Where the UI token comes from

Three sources, in this order — the first one available wins:

| Source | Set | Rendered |
|---|---|---|
| Configured value | `console.auth.uiToken` | on install **and every upgrade** |
| Existing Secret of that name | — | install only, adopted rather than replaced |
| Generated | — | install only, 40 random characters |

A fourth option sits outside the order: `console.auth.existingSecret` supplies the
whole Secret, and the chart creates none.

**A redeploy does not sign anyone out.** When the token was generated, the
Secret is rendered on install only and carries `helm.sh/resource-policy: keep`,
so an upgrade neither regenerates it nor reports it as changed.

That includes a renderer with no cluster — `helm template` piped to apply, CI, a
GitOps controller, a client-side dry run — where a cluster `lookup` returns
nothing and the old template therefore minted a fresh token.

Signing every browser out is a consequence an operator asks for, never one a
deploy causes.

**Rotating is a values edit**: set `console.auth.uiToken` and upgrade. It wins
over the existing Secret, so it takes effect on an install that already has a
token — it used to be checked last, which made it a silent no-op exactly there.

**The trade for stability:** once generated, the Secret is no longer part of the
release.

Deleting it by hand leaves the console pod unable to start (the Channel projects
it with `envFrom`), and the way back is `console.auth.uiToken`, not another
upgrade. The same trade the CRDs and the persistence claims already make.

The adapter master token behaves identically via `adapterAuth.token` /
`adapterAuth.existingSecret` — with a wider blast radius, since every per-adapter
token is an HMAC of it: changing it 401s every adapter until its pod restarts.

### Letting something else authenticate

With a proxy already in front, the console's own token is a second sign-in that
identifies nobody. Two values retire it — and they must be set together, because
the render fails otherwise:

```yaml
console:
  auth:
    enabled: false
    externalAuthenticator: oauth2-proxy   # cloudflare-access, envoy-ext-authz, …
```

The name is not verified — the chart cannot see what sits in front of it. It is
**recorded**, so "what protects this console?" is answerable from
`helm get values`, from the post-install notes and from review, rather than from memory.

With ingress-nginx and an oauth2-proxy deployed alongside, that is four
annotations on the console Ingress (`console.ingress.annotations`):

```yaml
nginx.ingress.kubernetes.io/auth-url: http://<proxy>.<ns>.svc.cluster.local:8091/oauth2/auth
nginx.ingress.kubernetes.io/auth-signin: https://$host/oauth2/start?rd=$escaped_request_uri
nginx.ingress.kubernetes.io/auth-cache-duration: "200 202 401 5m"
nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email,X-Auth-Request-Preferred-Username,X-Forwarded-User,X-Forwarded-Email,X-Forwarded-Preferred-Username
```

The last one does **two** jobs, and the second is the one worth understanding.

nginx sets each listed header from the auth subrequest, which also means a
client-supplied copy of it never reaches the console — a header oauth2-proxy
does not send is set empty and therefore dropped.

**List all six the console trusts**, not just the ones your proxy populates.
Listing only `X-Auth-Request-Email` would leave
`X-Forwarded-Preferred-Username` passing straight through from the client, and
the console prefers that one first.

The proxy also needs `set_xauthrequest = true`, or its `/oauth2/auth` response
carries no identity for nginx to copy and the console stays read-only.

What this mode requires of the proxy:

- **It must be the only route to the frontend.** A port-forward, or any pod in
  the release namespace, reaches `agentops-console:8080` directly and is served
  without question. The frontend's policy admits the release namespace and
  `networkPolicy.consoleFrom`. In a shared namespace, narrow that.
- **It must STRIP client-supplied identity headers.** The console *believes*
  `X-Forwarded-Email` and its five siblings. It cannot distinguish a header the
  proxy set from one a client sent, since both arrive on the same connection. A
  proxy that passes them through lets a caller choose their own identity. This
  is a requirement of every forward-auth deployment, not a peculiarity of this
  one — the console does not reimplement the check weakly.
- **It must set `X-Forwarded-Proto` from the connection it actually
  terminated, never relay a client's own copy.** The console reads it to
  decide the session cookie's `Secure` flag (`Secure: r.TLS != nil ||
  X-Forwarded-Proto == "https"`) — the same "only route to the Service" trust
  boundary above, one header over. `ingress-nginx` does this by default,
  computing the header from `$scheme` on the connection it received rather
  than passing a client-sent one through. Only `use-forwarded-headers: true`
  in its ConfigMap changes that, and it exists for a CHAIN of proxies this
  console does not need. Leave it off.
- **It should FORWARD one.** Without an identity the console is **read-only**:
  reads are served, writes are refused, and the masthead shows `unknown` with
  the reason. There is no `token` fallback in this mode — no token was proven,
  and a write log naming one asserts something untrue. Every write is recorded
  against a person or it does not happen.

What does **not** change:

- **An empty `uiToken` still authorizes nobody.** "No credential configured" and
  "no credential required" stay independent settings. The entire hazard is one
  being read as the other. A `false` with no authenticator named is half a
  declaration and leaves the console closed — in the chart, which refuses to
  render, and in the pod, which ignores it.
- **The token Secret is still created.** The console Channel projects it with
  `envFrom`, so a missing Secret is a pod that will not start. Re-enabling
  authentication is one value (`console.auth.enabled=true`) and the same token.
- **Authorization is still coarse.** Whoever is in sees everything the
  ServiceAccount can read. Per-user RBAC is not in scope.

## RBAC

Namespaced, read-only, bound to the ServiceAccount the ChannelAdapter reconciler
creates (`agentops-console-backend`), which the **backend** runs as. The
frontend holds no Role at all. The operator grants adapters nothing — this
Role is the chart's grant.

| Group | Resources | Verbs |
|---|---|---|
| `agentops.dev` | every kind **except** `Conversation` and `Signal` — `AgentCapability` and `Coordinator` included | get, list, watch |
| `apps` | deployments | get, list, watch |
| (core) | pods | get, list, watch |
| `batch` | cronjobs | get, list, watch |

The pod, deployment and cronjob grant is a deliberate widening past
`agentops.dev`. Image digests, restart counts, pod failure reasons and the node
a pod runs on exist in no CR, and an operations console that cannot see a
CrashLoopBackOff is not one.

**A split release adds a second, narrower Role**: the same account, `pods`
`get`/`list`/`watch` alone, in the conversations namespace — where runtime
pods now run.

The console reads `CONVERSATION_NAMESPACE`, defaulting to `POD_NAMESPACE`. It
watches both. A conversation's own pod stays on the Infrastructure view either
way.

**`Conversation` and `Signal` are the two kinds this Role no longer names.**
The console reads both through the manager's
[state read surface](contracts.md#the-state-read-surface) instead, over its
own `ChannelAdapter`'s derived token — no RBAC on either kind, and the
`ChannelAdapter/console` CR carries `spec.stateAccess: true` for exactly
this reason.

- **The Components and Infrastructure views are drawn from it.** A component is
  a Deployment, a CronJob, an adapter CR or a runtime image, and a pod's box is
  its `spec.nodeName`.
- **The housekeeping CronJob is why `cronjobs` is here.** It is a component,
  and the topology draws it.

## Values

| Value | Default | Meaning |
|---|---|---|
| `console.enabled` | `true` | the whole component |
| `console.name` | `console` | ChannelAdapter/SignalAdapter CR name. The backend's workload, SA and Service are always `agentops-console-backend` |
| `console.channelName` | `""` (= `name`) | Channel CR pipelines reference |
| `console.signalSourceName` | `""` (= `name`) | SignalSource it originates from |
| `console.write.enabled` | `true` | gates both write paths |
| `console.metrics.url` | `""` | optional Prometheus/VictoriaMetrics query endpoint for long windows |
| `console.backend.image.repository` / `.tag` | the release image | the backend image, `agentops-console-backend` |
| `console.backend.port` | `8080` | the port the backend listens on, the `ChannelAdapter`'s `spec.port` |
| `console.frontend.image.repository` / `.tag` | the release image | the frontend image, `agentops-console-frontend` |
| `console.frontend.replicas` | `1` | the frontend scales, the backend does not |
| `console.frontend.resources` | `{}` | the frontend's resources. `console.resources` applies to the backend |
| `console.image` | retired | ignored, and `NOTES.txt` names the keys above |
| `console.port` | `8080` | browser-facing port, the frontend Service's. The Ingress targets it |
| `console.defaultLook` | `workspace` | the look a viewer who chose none gets. `classic` is tolerated with a warning and falls back |
| `console.defaultTheme` | `default` | the theme a viewer who chose none gets. An unknown id fails the render and names the known ones |
| `console.modules.<id>.enabled` | `true` | one switch per module: `overview`, `queues`, `config`, `topology`, `conversations`. An unknown id fails the render and names the known ones |
| `console.auth.existingSecret` / `.uiToken` | `""` | supply or pin the browser token instead of generating one |
| `console.auth.enabled` | `true` | whether the console authenticates browsers itself. `false` requires the next value |
| `console.auth.externalAuthenticator` | `""` | **required** when `auth.enabled: false` — names what authenticates instead (see the trust boundary) |
| `console.ingress.enabled` | `false` | see the trust boundary above before enabling |
| `console.ingress.host` | `""` | **required** when enabled — a hostname cannot be guessed |
| `console.ingress.extraHosts` | `[]` | additional hostnames serving the same console. Each gets a rule and is covered by the derived certificate |
| `console.ingress.className` | `""` | `ingressClassName` |
| `console.ingress.annotations` | `{}` | merged with the cert-manager annotation when `tls.clusterIssuer` is set |
| `console.ingress.labels` | `{}` | merged onto the Ingress alongside the chart's own |
| `console.ingress.path` | `/` | root only — a non-root value fails the render (see the trust boundary) |
| `console.ingress.pathType` | `Prefix` | `Prefix`, `ImplementationSpecific` or `Exact` — all work at the root |
| `console.ingress.tls.secretName` | `""` | existing certificate Secret. `tls[].hosts` is derived from `host` + `extraHosts` |
| `console.ingress.tls.clusterIssuer` | `""` | cert-manager issuer: adds the annotation and derives `secretName` when unset |
| `console.ingress.tls.existing` | `[]` | raw `tls[]` entries, used verbatim and taking precedence over the derived form |

`console.ingress.tls` also still accepts the pre-6.x **list** form (raw Ingress
`tls` entries), rendered verbatim so existing values files and
`helm upgrade --reuse-values` keep working.

The map form above is its replacement — it derives the hostnames, so a rule host
and a certificate host cannot drift apart.

## Building it

The console is one directory, `platform/console`, that builds **two images**.
It is one Go module and one npm workspace root. Only the backend holds Go.

| Dockerfile | Image | Builds |
|---|---|---|
| `Dockerfile.backend` | `agentops-console-backend` | `cmd/backend`, with no browser bundle in it |
| `Dockerfile.frontend` | `agentops-console-frontend` | the workspace's bundle served by nginx with `nginx.conf`, no Go |

Each has a `.dockerignore` beside it. The backend copies no `ui/` tree and the
frontend copies no `.go` file. A release tags them apart, as
`console-backend-v<semver>` and `console-frontend-v<semver>`.

The frontend is React 18 + TypeScript + Vite + PatternFly 6, Kiali's stack, so
Kiali familiarity is inherited rather than imitated. npm exists at build time
only, inside `platform/console` and the frontend image.

```sh
cd platform/console
make ui            # build the workspace into ui/shell/dist
make build         # the backend binary, which embeds nothing
make test          # Go tests + the workspace's suites
npm run check:modules   # build each module's UI alone and assert rules a to e
```

For UI work, run `npm run dev` in `platform/console` (it proxies `/api` to
`localhost:8080`) against a backend started locally or port-forwarded from the
cluster. The dev server serves the bundle itself, so a UI edit needs no image
build.

To check the image, build `Dockerfile.frontend` and run it read-only and
non-root, with a container named `agentops-console-backend` on its network.
