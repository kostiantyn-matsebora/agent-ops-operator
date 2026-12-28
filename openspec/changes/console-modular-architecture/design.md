## Context

See `proposal.md` for why. This page settles how.

The console is one Go process that is a channel adapter, the backend for the browser and the host of the single-page application. It carries two adapter identities in one pod.

The decision is two containers. The console backend is the container of the console's channel adapter and signal adapter and keeps both identities, as today. The frontend hosts the application and holds no credential.

### Vocabulary

This change uses the C4 model's words.

| Word | Means here |
|---|---|
| Container | A separately running, deployable unit. The console has two, the **console backend** and the **console frontend** |
| Component | A group of related functionality inside a container, not separately deployable |
| Module | A feature slice of two components, one in each container, kept in one directory. `conversations` is its backend component plus its UI component |
| BFF core | The component of the console backend holding login, session, identity headers, the module registry and manifest endpoint, the read-only Kubernetes source and the manager client |
| Shell | The component of the frontend holding navigation, the look and theme, the module loader and the SDK |
| The BFF | Only the browser-facing API role of the console backend, where that role is meant |

**The console backend holds** the console signal adapter, the console channel adapter, the BFF core and one backend component per module (`overview`, `queues`, `config`, `topology`, `conversations`).

**The frontend holds** the shell and one UI component per module.

This repository's older word "component" (`structure.md`: a directory built into one image) corresponds to a C4 container. This change uses the C4 meanings, and rewriting `structure.md` and `terminology.md` wholesale is not part of it, except the one `terminology.md` row below.

**Documentation requirement.** `terminology.md` SHALL gain one row that maps the old word to the new.

| Retired | Use instead | Why |
|---|---|---|
| "component" for a directory built into one image | container (C4). "Component" means a group of functionality inside a container | the console change uses the C4 meanings, and the old word would collide with them |

"Component" is an ordinary word, so a pattern guard cannot hold the old meaning, and the row is the whole record. The retired-vocabulary entries this change adds are the `agentops-console` image string and the `classic` look.

Tasks 15.1.4 and 15.1.5 write the row and the entries.

### The containers

```mermaid
flowchart LR
  viewer([Viewer])
  proxy[Auth proxy and ingress]
  subgraph console [Console]
    fe[Console frontend]
    be[Console backend]
  end
  future[Future module backends]
  mgr[Manager]
  k8s[(Kubernetes API)]
  metrics[(Metrics backend)]
  viewer -->|HTTPS| proxy
  proxy -->|identity headers| fe
  fe -->|api and live stream| be
  be -->|ops stream, ack, state reads, activity| mgr
  be ==>|signals and commands, the writes| mgr
  be -->|get, list, watch only| k8s
  be -.->|optional, history| metrics
  be -.->|later, one per module| future
```

The thick edge is the only write the console backend makes. The dotted edges are optional or future. The frontend holds no credential and reaches only the console backend.

### The components of the console backend

```mermaid
flowchart LR
  fe[Console frontend]
  mgr[Manager]
  k8s[(Kubernetes API)]
  metrics[(Metrics backend)]
  subgraph be [Console backend]
    core[BFF core]
    chan[Console channel adapter]
    sig[Console signal adapter]
    ov[overview]
    qu[queues]
    cf[config]
    tp[topology]
    cv[conversations]
  end
  fe -->|api, live stream| core
  core -->|routes under api id| ov & qu & cf & tp & cv
  chan -->|op, via contract| cv
  cv -->|typed input, via contract| sig
  ov -->|rollup inputs, via contract| qu & cf & tp & cv
  tp -->|conversation counts, via contract| cv
  chan -->|ops stream and ack| mgr
  sig ==>|signals, write| mgr
  cv ==>|commands, write| mgr
  core -->|state reads, activity| mgr
  core -->|get, list, watch| k8s
  ov -.->|optional history| metrics
```

Components talk only through each other's `contract` packages. The two adapter components do not call each other, and `conversations` never posts to the manager except through the signal adapter's contract and its commands. Every module component also uses the BFF core's shared services, left off the diagram.

### Order of archive

**`channel-output-only` (#590) is archived first.** That change defines the write identities, the `/command/*` surface, the reply signal and the receipt-only adapter. This change decides only which process holds which identity.

Every `console-adapter` and `console-application` requirement below is written against the text as it will stand after that archive. A requirement that change added is MODIFIED here. A requirement it left alone is quoted from today's spec.

### Facts the decisions rest on

| Fact | Where |
|---|---|
| The console's `ChannelAdapter` names the image, the port, the read-only account and `stateAccess`. Its `SignalAdapter` is `servedBy` it and owns no workload | `chart/templates/console.yaml` |
| The `ChannelAdapter` reconciler injects the channel token and, for a `SignalAdapter` that is `servedBy` it, the signal token into its pod | `channeladapter_controller.go` |
| A `Channel`'s `credentialsSecretRef` is projected as `envFrom` under `AGENTOPS_CRED_<CHANNEL>_`, and its `config` is read live from `GET /channel/channels` | `channel-adapter-lifecycle`, `docs/contracts/channel-adapter.md` |
| A reconciler injects the derived token only into the Deployment it owns, and projects only the served sources' `credentialsSecretRef` | `signal-adapter-lifecycle`, `channel-adapter-lifecycle` |
| A `ChannelAdapter` with `spec.port` gets a Service `agentops-adapter-<name>` (the console's, `agentops-console-backend`, see D16), and its pod carries `agentops.dev/adapter: <name>` | `channel-adapter-lifecycle`, `platform/manager/internal/controller` |
| A `ChannelAdapter` may carry `stateAccess`, so its derived channel token opens the state read surface | `channel-adapter-lifecycle` |
| The reconciler sets no probe on an adapter pod | `signaladapter_controller.go` |
| The console's policy today admits the whole release namespace and the peers named by `consoleFrom` | `chart/templates/networkpolicy.yaml` |
| The Ingress backend was the Service the channel adapter's reconciler owns, which was the console backend's and is now the frontend's `agentops-console` | `console-ingress` |
| The image `agentops-console` is built from `platform/console/Dockerfile`, which builds the UI and embeds it in the Go binary | `platform/console/Dockerfile` |
| An image is derived from a directory path, one image per directory | `.github/components.sh` |
| The manager's own policy already admits every pod labelled `app.kubernetes.io/name: agentops-adapter` on its API port | `chart/templates/networkpolicy.yaml` |

### The audit of every `console-*` capability

Every existing capability has one owner afterwards. The last column says whether this change writes a delta.

| Capability | Owner afterwards | Delta here |
|---|---|---|
| `console-activity-replay` | `topology` module | none |
| `console-adapter` | the console backend's channel side, and the `conversations` module for the typed message, the commands and the transcript | modified |
| `console-application` | split by requirement, see the next table | modified |
| `console-bulk-close` | `conversations` module | none |
| `console-chat-layout` | `conversations` module, drawn by the look | modified |
| `console-conversation-tree` | `conversations` module | none |
| `console-deployment` | the chart | modified |
| `console-ingress` | the chart and the frontend | modified |
| `console-live-runs` | `conversations` module, and `topology` for activity badges | none |
| `console-live-updates` | the shell's live-update channel, each module supplying its own events | none |
| `console-looks` | the shell | modified |
| `console-origination` | `conversations` module | none |
| `console-quick-actions` | `conversations` module | none |
| `console-signals` | `conversations` module | none |
| `console-thread-live-cues` | `conversations` module | none |
| `console-topology` | `topology` module | none |
| `console-unread` | `conversations` module | none |
| `console-workspace-feedback` | the shell for connection state and motion, `conversations` for the viewer's own actions | none |
| `console-workspace-look` | the shell's one look, hosting module pages | modified |

`console-application` is the one capability that spans several owners.

| `console-application` requirement | Owner |
|---|---|
| Fans in every source the browser must not touch | the BFF core, shared by every module |
| Snapshots are authoritative and the stream carries cursors | the BFF core, with the shell's live-update channel in the browser |
| The overview page reports the installation | `overview` |
| Queue state is a first-class view | `queues` |
| A metrics backend extends history and is optional | `overview` |
| The configuration browser renders and cross-checks every CR | `config` |
| The transcript renders agent output as structure | `conversations` |
| Reads are authenticated, writes require identity | the BFF core, with `write` enforced per module |
| The set of trusted identity headers is a published interface | the BFF core and the frontend |

`console-live-runs` needs no delta. Its transcript is still an in-memory overlay fed by ops, and `channel-output-only` already moves its composer to the signal lane.

## Goals / Non-Goals

**Goals:**

- Two containers. The frontend holds no credential and the console backend holds exactly the identities it holds today, plus the command credential.
- Every console behaviour has one owner, a module, the shell or the BFF core.
- A module is one directory holding its backend component and its UI component, so a feature is added or removed in one place.
- A later backend (a pipeline editor, a control plane) is a new module with no change to the shell or the BFF core.
- A module can be lifted out later. Five rules and a check keep that true from the first day.
- A theme is a contract, so a new palette reaches every module without editing one.
- Adopter-visible behaviour does not change, except the three exceptions below.

**Non-Goals:**

- The Builder and Control plane modules and their backends.
- Module Federation. The loader seam is built and the remote loader is not.
- Egress policies.
- Any behaviour change beyond the three exceptions.

**The three exceptions to "no adopter-visible change":**

1. The `classic` look is removed.
2. The image, the values and the workloads change: two images and two workloads in place of one.
3. The default theme's status ramp is lighter or darker by a small step, so the four statuses separate in grayscale (D8).

## Decisions

### D1. Two processes, two images

| Process | Directory | Image | Owned by |
|---|---|---|---|
| Console backend, also the console's channel adapter | `platform/console`, `Dockerfile.backend` | `agentops-console-backend` | the console's `ChannelAdapter` |
| Frontend | `platform/console`, `Dockerfile.frontend` | `agentops-console-frontend` | the chart |

`agentops-console` is retired. A retired image is not republished. No `channels/console` directory and no `agentops-channel-console` image exist.

The console backend holds the console's channel adapter and signal adapter components and the browser-facing API. It follows today's console: a Go module with the shared recipe, now with its own Dockerfile variant.

### D2. One directory per module, and one directory that builds two images

`platform/console` becomes one Go module and one npm workspace root.

```
platform/console/
  go.mod                      the console backend, one module
  package.json                the npm workspace root
  Dockerfile.backend          -> agentops-console-backend
  Dockerfile.frontend         -> agentops-console-frontend
  layering.json               the import table of this component
  cmd/backend/
  nginx.conf                  the frontend's one server block (D16)
  internal/
    channel/                  the console channel adapter component
    signal/                   the console signal adapter component
    core/                     the BFF core: session, identity, the module registry, the live stream,
                              the read-only Kubernetes source, manager clients, feeds
  modules/
    queues/
      contract/ trigger/ handler/ domain/ source/ module.go     the module's backend component
      ui/                                                       the module's UI component, one npm package
    overview/ config/ topology/ conversations/                  the same shape
  ui/
    sdk/                      the versioned SDK package
    shell/                    the shell, the looks, the themes
```

A module's two components share a directory and no source. They meet through the module's HTTP routes. Each Dockerfile has a `<Dockerfile name>.dockerignore` beside it, so `Dockerfile.backend` copies no `ui/` tree and `Dockerfile.frontend` copies no `.go` file.

**What changes in `.github/components.sh`.** One rule is added and none removed.

| Rule | Today | After |
|---|---|---|
| A directory ships an image | a `Dockerfile` or a `go.mod` | the same, and a `Dockerfile.<variant>` ships one image per variant |
| The component name of a variant | not applicable | `<component derived from the path>-<variant>` |
| A directory with variants and a `go.mod` | not applicable | ships the variants only, never the shared-recipe image |
| Uniqueness assertion | over derived names | unchanged, and it covers variants |

The context stays the directory and `dockerfile` is the variant's file.

- `release.yml` parses `<component>-v<semver>` and looks the component up in this list, so it needs no change.
- `console-backend-v1.2.0` and `console-frontend-v1.2.0` are two tags.
- `image-scan.yml` and the `images` matrix read the same list.
- `ci.yml` loses the step that builds the UI before the Go build, because the console backend embeds nothing. It gains a node job for the workspace.

**What changes in `structure.md`.** The first rule, "PATH = PUBLISHED IDENTITY", gains one sentence for the variant rule. The `platform/` row lists `console` as two images. The `platform/console/` section is rewritten for the console backend, the frontend and the modules.

Rejected:

| Alternative | Why not |
|---|---|
| Two directories, `platform/console-backend` and `platform/console-frontend` | a module's two components would sit in two trees, which is the split this change exists to avoid |
| A Go module per module | every module would carry its own `go.mod` and the import check could not see across them |
| One image holding the console backend and the frontend server | it keeps the failure domain and the identity the split removes |
| An image per module | out of scope, and `Dockerfile.<variant>` leaves the door open |

### D3. Which process holds which identity

The question is how the console backend obtains its identities. The console backend is the workload of the console's `ChannelAdapter`, so the reconciler already injects what it needs, exactly as it does today.

**Decision.** The console's `ChannelAdapter` owns the console backend's Deployment and Service. The console's `SignalAdapter` is `servedBy` it and owns no workload. The chart renders the frontend.

| CR | Names | Result |
|---|---|---|
| `ChannelAdapter/console` | the console backend image, `port`, the console backend's read-only account, `stateAccess: true`, `echoesOwnMessages: false` | a Deployment, a Service `agentops-adapter-console` and the derived channel token |
| `SignalAdapter/console` | `servedBy` the `ChannelAdapter` | no workload, and the derived signal token injected into the console backend pod |
| `SignalSource/console` | `adapter: console` | the source a Pipeline claims, with no credential and no configuration |
| `Channel/console` | `adapter: console`, `credentialsSecretRef`, `config` | the credentials as `AGENTOPS_CRED_CONSOLE_*`, and the settings read live from `GET /channel/channels` |

**How each identity reaches the console backend pod.**

| Identity | Route | Changed by this proposal |
|---|---|---|
| Channel | the injected `ADAPTER_TOKEN`, derived | no |
| Signal | the injected `SIGNAL_ADAPTER_TOKEN`, derived, through `servedBy` | no |
| State read | the channel token, opened by `stateAccess: true` on the `ChannelAdapter`. The chart holds no state-read credential for the console | no |
| Command | the key `commandToken` in the Secret the console `Channel` names in `credentialsSecretRef`, projected as `AGENTOPS_CRED_CONSOLE_commandToken` | new key |

No CR field and no reconciler behaviour changes. `stateAccess` stays on the `ChannelAdapter`, where it is today, and the console backend's settings stay on `Channel.spec.config`.

**The command credential.** `channel-output-only` renders the credential as its own Secret and projects it into the manager. The ChannelAdapter reconciler projects only a `Channel`'s credentials, so the console backend can receive the value only as a key of the console `Channel`'s Secret.

One value therefore lives in two Secrets. The chart SHALL resolve it once, write it to both, and a render test SHALL prove the copies equal, on a fresh install and on an upgrade.

`channel-output-only` task 7.3 and its design D-a are worded to match: the credential is projected into the manager, and the console receives a copy as a key of its `Channel`'s Secret, with a render test that the copies are equal.

Rejected:

| Alternative | Why not |
|---|---|
| The console backend is the workload of the `SignalAdapter` (the earlier draft) | the console backend is the channel adapter too, and two reconcilers cannot own one pod. It would also move `stateAccess` and the settings off the `Channel` for nothing |
| `commandToken` through the `SignalSource`'s `credentialsSecretRef` | the ChannelAdapter reconciler projects `Channel` credentials only, so the key would never reach the pod |
| The console backend references the manager's Secret directly | the console backend's credentials arrive as `envFrom` from the `Channel`'s one reference, and no CR field names a second Secret |
| The manager references the console's Secret instead | the manager would depend on an optional bundle, and `console.enabled: false` would leave the command surface without its credential |
| A list-valued `credentialsSecretRefs` on the `Channel` | a CRD and reconciler change to avoid one copy of one value |
| The console backend is a chart-rendered Deployment | the chart may not mint the derived tokens, and the manager would need a new way to hand them over |
| One Deployment, two containers in one pod | the frontend would sit in the pod that holds the credentials, which the split exists to prevent |
| The console backend reads the state-read credential from a chart Secret | a fifth holder of a credential whose derived alternative already exists |

### D4. The console backend is a modular monolith in the manager's layout

The console backend follows `manager-modulith` D1 to D12. It does not wait for that change. Where the layouts differ the console backend says so here.

| Layer | Holds | May import |
|---|---|---|
| `contract` | commands, queries, results and plain data. The only package another component imports | the kernel |
| `trigger` | the HTTP routes and the live-update publishers | `contract`, `handler` and the BFF core |
| `handler` | one command or one query each, holding no rule | `domain`, the module's `source`, other modules' `contract`, the BFF core |
| `domain` | the rules, over plain data | nothing outside the module |
| `source` | the component's readers of and clients for an upstream system | the BFF core |

The layers apply to every backend component, the five module components and the two adapter components. The BFF core is shared code and not a layered component. The table also lists the allowed edges between components.

| From | To | Through |
|---|---|---|
| Channel adapter | `conversations` | its `contract` |
| `conversations` | Signal adapter | its `contract` |
| Channel adapter | Signal adapter | no edge, and the reverse is refused too |

The import check enforces these edges against the layering table.

`source` replaces the manager's `store`. The console backend owns no state, so there is no store, no record type and no persisted layout. It rebuilds every view from the manager and from Kubernetes.

Each module has one composition entry. `cmd/backend/main.go` reads configuration, opens the BFF core and calls the entry of each enabled module.

**Shared with the manager, parameterised by the root:**

| Shared | Parameter |
|---|---|
| The table format of `layering.json` | the file at each root |
| The import check script, its baseline mechanism and its report of file, line and rule | `--root`, and the layer names read from the table |
| `.claude/rules/layering.md`, generated from the tables | one section per root |
| The three skills adapted from `ardanlabs/service` | none |
| The size limits and the `ci-green` reporting | the root's own values |

**A dependency on `manager-modulith`.** The manager's check names its layers `store` and friends. This change needs the layer names read from the table, so `source` is a table entry and not a code change.

- If that change merges first, the check is already data-driven.
- If this change merges first, the check is generalised here.

**Command and query processors.** `command-query-processor-library` is adopted only when its Go library exists. Until then a module has plain contract packages.

A handler is a function from a contract type to a contract result. Adopting the library later changes a handler's signature and nothing at a module boundary.

Rejected:

| Alternative | Why not |
|---|---|
| Layer first (`app`, `business`) | a module would be spread over three trees |
| A `store` package kept empty for symmetry | a layer that holds nothing invites state the console backend must not own |
| Waiting for the processor library | a plain contract package is what the library formalises |

### D5. A module's backend component

**Registry.** `internal/core` holds the registry. A module's entry registers its `id`, its version, its SDK range, its permissions and its routes. `GET /api/modules` answers from the registry.

**Routes.** Every module route lives under `/api/<id>/`. The prefix is what lets the BFF core answer a disabled module with `404` and the error `module_disabled`. The first five modules adopt it. The browser API is internal to the console, and the UI is its one consumer.

| Today | After |
|---|---|
| `/api/overview`, `/api/charts` | `/api/overview/...` |
| `/api/queues` | `/api/queues/...` |
| `/api/config`, `/api/findings` | `/api/config/...` |
| `/api/topology`, `/api/activity` | `/api/topology/...` |
| `/api/conversations`, `/api/sources`, `/api/vocabulary`, `/api/channel/feed` | `/api/conversations/...` |
| `/api/login`, `/api/logout`, `/api/session`, `/api/stream` | unchanged, the BFF core's |

**Read-only Kubernetes, by construction.** The BFF core exposes one Kubernetes source type. Its method set is `Get`, `List` and `Watch`. A module's `source` receives that type and nothing wider. A write call does not compile. The Role is the second lock and not the first.

**The gateway pattern.** A new backend is a new module. It adds its directory, a `source` that holds the credential for that backend, routes under `/api/<id>/` and a manifest. The shell, the BFF core, the frontend server and the other modules do not change.

The browser never reaches the backend.

**Settings.** The registry reads `console.modules.<id>.enabled` from the console `Channel`'s `config`. A disabled module is never composed. Its routes do not exist and its entry in `GET /api/modules` is absent.

**Cross-module reads.** The five modules read each other only through `contract`.

- `topology` reads the conversation counts it badges from `conversations`.
- `overview` reads the problem rollup inputs from the others.
- The BFF core owns the single activity stream and the two state feeds. There is one upstream connection each, and every module subscribes.

### D6. The frontend: shell, SDK, manifest and the loader seam

| Package | Holds |
|---|---|
| `sdk` | tokens and theme context, look context, the API client (talks only to the console backend), the session, the live-update subscription, the manifest types. Versioned |
| `shell` | login, navigation, the router, the look and theme switch, the module registry, the loader, the one look |
| `modules/<id>/ui` | the module's UI component, its pages and a manifest |

**The manifest** has `id`, `routes`, `nav`, `permissions`, `sdk` and `load`. `load` returns the module's pages.

**The loader seam.** The shell calls only `load()`. Today it is a dynamic import and each module is a lazy chunk. A later change can replace one module's `load` with a remote fetch and touch no shell file and no other module.

**The module list** comes from `GET /api/modules`. The shell loads a module only if the list names it and the build holds its manifest. A listed module with no manifest is skipped and the browser console records the id and the reason.

**The five extraction rules** apply to the UI component and are requirements in `console-modules`.

| Rule | Is |
|---|---|
| a | one workspace package per module, the component library, the framework, the router and the query library as peers |
| b | a module imports only the SDK |
| c | self-contained styles, tokens only, no global CSS and no side-effect import |
| d | routes, nav and permissions in the manifest, the shell owns the router |
| e | state and data through the SDK, no store and no connection of its own |

**The check.** One required check builds each module's UI component alone, with the SDK and the peers installed and no shell and no other module present.

It also asserts rules a to e over the component's source and names the module and the rule on a failure.

**The boundary test is generalised, not dropped.** Today `boundary.test.ts` asserts three things.

- The model layer imports no presentation.
- A look imports no other look.
- A look does not import the API client.

It keeps all three. It gains the SDK rule (the SDK imports no module and no look) and rule b.

**Where the five modules' UI comes from.** Today's `model/`, `api/`, `graph/` and `looks/*/pages` are split. Each module takes the model files and pages that only it uses. What two modules need moves into the SDK or the shell. Nothing is shared by copying.

Rejected:

| Alternative | Why not |
|---|---|
| Module Federation now | out of scope, and the seam makes it a later swap |
| A module list compiled into the shell | an undeployed module would still ship and show |
| A module registering routes at run time | the shell could not hide a route by permission or list it in the manifest |
| One shared global store | rule e. A module could depend on another through it |

### D7. The frontend is the single entry

The frontend is nginx over the static bundle, configured by one `nginx.conf` baked into the image (D16). It serves the pre-compressed assets, the entry-page fallback and the cache headers from that file, with no Go in the image.

| Behaviour | Rule |
|---|---|
| A path that is not an asset and not under `/api` | the entry page |
| A missing path that names a hashed asset | `404`, never the entry page |
| An asset with a content hash in its name | cached for a long time, immutable |
| The entry page and the manifest files | never cached |
| `/api`, the live stream included | proxied to the console backend, unbuffered, never cached by the frontend |

**Identity headers.** The auth proxy sets the headers at the ingress.

- nginx forwards every request header to the console backend, and names the four `X-Auth-Request-*` identity headers explicitly so none is dropped.
- It rewrites no identity header. It adds the standard `X-Real-IP`, `X-Forwarded-For` and `X-Forwarded-Proto` proxy headers, none of which is an identity header, and `X-Forwarded-Proto` keeps the scheme the Ingress reported.
- The console backend trusts the headers only because its policy admits requests from the frontend alone.

The published interface requirement keeps its meaning. It gains the statement that the frontend forwards the set unchanged, and a scenario for each of passing a header and inventing none. The documented list is still checked against the console backend's source.

Rejected:

| Alternative | Why not |
|---|---|
| The console backend serves the files | the console backend would again be the one process the browser reaches |
| Ingress path rules for `/api` | the ingress would need two rules and the port-forward would need two ports |

nginx was first rejected here for adding a second base image to scan and patch
while the serving logic already existed in Go. D16 reverses that: a static
server with a reverse proxy is nginx's whole job, the Go frontend was
unnecessary, and one origin removes CORS.

### D8. Three levels of colour: scheme, theme, look

| Level | Decides | Exists |
|---|---|---|
| Colour scheme | light, dark, auto | yes |
| Theme | a named token set | new |
| Look | shell layout only | yes, with one look |

**The theme contract** names the semantic tokens in `console-theming`: brand, accent, a status ramp, surfaces, text, borders, code and graph. The current palette is the default theme and its values do not change, except the status ramp below.

**Resolution** is `?theme=` over the viewer's stored choice over the install default over the build default. A name that is unregistered at any step is skipped.

**The status ramp** differs in lightness as well as hue, and no status is carried by colour alone. A grayscale render must separate the four.

The default theme's ramp did not meet that, so its lightness was adjusted. Warning and neutral moved in light, and success and danger moved in dark. Every other token keeps its value. The shift is small, and the hues stay recognisable.

**Enforcement.** A required check fails a literal colour or a custom property defined outside the contract. A visual test renders every registered module under every registered theme in both schemes.

**The chart value** `console.defaultTheme`, default `default`, reaches the console backend as a key of the console `Channel`'s `config`. The session carries it. An unknown value fails the render, as `console.defaultLook` does today.

Rejected:

| Alternative | Why not |
|---|---|
| A theme per look | a new palette would need one definition per layout |
| Letting a module define its own variables | rule c. One module's variable would escape the contract |
| Leaving theme folded into the look | the removal of `classic` would then remove the only way to change colour |

### D9. The `classic` look is removed and the registry stays

The registry keeps one look. The switcher is hidden while one is registered. The requirements that compared looks reduce to one look.

| Input | Outcome |
|---|---|
| `console.defaultLook: classic` | the render succeeds. The chart passes the value. The console backend logs one line at start naming it and reports `workspace`. `NOTES.txt` carries a warning |
| `console.defaultLook: sparkly` | the render fails and names `workspace` |
| A stored viewer choice of `classic` | falls through the existing unregistered-look rule and is replaced |
| `?look=classic` | falls through the same rule |

The chart tolerates `classic` and not other names because an operator may have set it on a release this change upgrades. It fails the others because a typo is something the operator can fix at once.

`console-chat-layout` described the `classic` layout in its first requirement. It also said every other requirement in it described `classic` only.

The other requirements describe behaviour the `workspace` look also has: scopes with counts, selection by keyboard, resizable panes, collapse to icons, narrow windows and closed conversations. They are kept.

The first requirement is removed. A new one holds for any look and defines the words the rest use.

### D10. Network and identity per edge

The full table is in `console-network-identity`. In short:

| Workload | Kubernetes identity | Manager identities | Admits ingress from |
|---|---|---|---|
| Frontend | the floor account, no token mounted | none | the release namespace and the peers `consoleFrom` names, as today |
| console backend | its own account with a read-only Role | channel, signal, state read, command | the frontend pods |

**Labels.** The frontend's selector labels come from one chart helper, which its Deployment, Service and policy all use.

The console backend pod carries the labels the reconciler sets, `app.kubernetes.io/name: agentops-adapter` and `agentops.dev/adapter: <name>`. The console backend's policy selects on the second, built from `console.name` and never from the channel's name.

A render test proves each policy selects exactly the pods of the workload it names. This is the failure `networkpolicy.yaml` already documents: a policy that selects the wrong label leaves a pod unrestricted and looks correct.

**The manager's policy needs no change.** It admits every pod labelled `app.kubernetes.io/name: agentops-adapter`, which the console backend carries. The console-specific rule on `agentops.dev/adapter: <name>` is already redundant beside it and stays, since removing it is not this change. The manager's policy does not admit the frontend.

**The frontend keeps today's admission.** The console's policy today admits the release namespace and `consoleFrom`. The frontend inherits it unchanged, because this proposal excludes every other behaviour change. The console backend's policy is the new restriction, and it admits the frontend alone.

`TestEveryWiredFlowIsAllowed` gains the frontend to console backend edge. The console backend's Role keeps today's read rules and gains no verb. A system test proves the isolation in a cluster that enforces policies.

**A residual risk, stated.** The console backend trusts identity headers because the policy admits only the frontend. In a cluster whose network plugin ignores policies, a stray pod could send a forged header to the console backend.

That risk exists today, since any pod can reach the console. The frontend holds no token, so a shared secret between the two is not available. See Risks.

### D11. What the console backend does as the channel adapter

The channel side is what the console does today, minus the writes `channel-output-only` removes. It reads `GET /channel/ops/stream?adapter=console` and acknowledges each op with `POST /channel/ops/{id}/ack`. It posts nothing through the channel contract.

Ops arrive at the console backend directly. A busy acknowledgement, a farewell, a closed-thread notice, a deletion notice and a thread-less notice are all ops, and the console backend renders them into the transcript as it does today.

The thread id is `console-<uid>`. The manager assigns it and the console backend never stores it.

**A console message is an ordinary signal.**

1. The browser sends the message to the frontend, and the frontend sends it to the console backend.
2. The console backend posts it as the console's signal adapter, as a new request or as a reply carrying `conversationId`.
3. The manager treats it as any signal, routes and queues it.
4. Every bound channel adapter receives it, the console's own included. The console declares `echoesOwnMessages: false`, so its own message returns to the console backend and confirms the pending one. Other channels do not get their own message echoed.

**The transcript** stays today's. It is a bounded in-memory overlay fed by ops and merged with the conversation's durable record, which the console backend reads through the state surface. The record wins where they differ.

### D12. Chart values, names and the manager

| Object | Name | Owned by |
|---|---|---|
| Frontend Deployment | `agentops-console-frontend` | the chart |
| Frontend Service | `agentops-console` | the chart |
| console backend Deployment | `agentops-console-backend` | the `ChannelAdapter` reconciler |
| console backend Service | `agentops-console-backend` | the `ChannelAdapter` reconciler, because `spec.port` is set |
| console backend account, Role, RoleBinding | `agentops-console-backend` | the chart |

The console backend's Service is the one exception to the `ChannelAdapter` naming rule `agentops-adapter-<name>`, see D16. The `SignalAdapter` owns no Service. The old Ingress backend was this Service, and the Ingress now names the frontend Service.

`agentops-console` stays the Service name because it is what an operator types for a port-forward and what the Ingress names. It moves from the old workload to the frontend. One console exists per release, so the fixed name does not collide.

**Values.** `console.name`, `channelName`, `signalSourceName`, `auth`, `ingress` and `metrics.url` keep their meaning. `console.port` keeps meaning the port a browser reaches, now the frontend Service's, and `console.backend.port` is the port the console backend's `ChannelAdapter` names in `spec.port`. `console.write.enabled` keeps it. `console.resources` now applies to the console backend.

| New value | Default | Meaning |
|---|---|---|
| `console.backend.image`, `console.frontend.image` | the release images | the two images |
| `console.backend.port` | `8080` | the port the console backend listens on |
| `console.frontend.replicas` | `1` | the frontend scales, the console backend does not |
| `console.frontend.resources` | empty | the frontend's resources |
| `console.defaultTheme` | `default` | the install's default theme |
| `console.modules.<id>.enabled` | `true` | one per module. An unknown id fails the render and names the known ids |

`console.image` names the retired image. A value set there is ignored and `NOTES.txt` names the keys that replace it.

**Replicas.** The console backend is a singleton with `Recreate`. It holds the ops loop, the browser streams and the multiplexed feeds. The frontend holds no state and rolls.

**The manager.** No CRD field, reconciler behaviour, route or policy changes. The `CHANNEL_RECEIPT_ADAPTERS` default of `console` still names the adapter. The manager-side dependency is `channel-output-only` alone.

### D13. The console backend is verified as both adapters

The console backend is one process that plays a channel adapter and a signal adapter. Each role complies with its own contract and the repository's black-box suite verifies both (`contract-conformance-suite`).

**Decision.** The console backend binary is listed among the suite's implementations under test and passes the channel set and the signal set.

| Obligation | Bites for one process in both roles because |
|---|---|
| `ADA-5` | an op the channel side renders must never come back as a signal from the signal side |
| `ADA-14`, `ADP-2` | the signal side propagates the correlation id verbatim from the conversation record, and the channel side never derives one |
| `ADP-3` | the signal side applies no dedup, cooldown or grouping, though the process holds the state to do it |
| Receipt-only acknowledgement | the channel side acknowledges on receipt and calls no `/done` |

The two adapter components do not call each other, which is what keeps these obligations true by construction. The requirement is in `console-adapter`.

### D14. Test strategy

| Tier | What it covers |
|---|---|
| Unit, Go | each console backend module's `domain` and `handler` with its `source` faked, the module start test that composes each module alone, the layering import check with a planted violation, the read-only Kubernetes source (a unit test that the method set is `Get`, `List` and `Watch`), the frontend server's caching and fallback and the header pass-through |
| Conformance suite | the console backend binary under test, the channel set and the signal set, with the four obligations of D13 |
| Unit, channel side | acknowledges each op once, tolerates a re-offer, and posts nothing through the channel contract |
| Unit, UI | vitest per package, the generalised boundary test, the theme contract and resolution tests |
| Standalone module build | each module built alone, the five rules asserted, a failure naming module and rule |
| Chart render | two workloads, the identities of the table above, the frontend's label helper, every policy selecting only its pods, `classic` tolerated with the warning, `console.defaultTheme` and `console.modules` validation, the `commandToken` copy equal to the manager's command credential |
| `TestEveryWiredFlowIsAllowed` | every edge of the new table |
| Mocked browser tier | runs against the frontend and the console backend together with the manager and the cluster mocked. It runs once per registered look, and at each of the named viewports |
| Visual | every registered module under every registered theme in both schemes, and a grayscale render of the status ramp |
| `e2e-live` | against a real install, through the frontend Service, including the live stream |
| System lane | in a cluster that enforces policies. A stray pod does not reach the console backend. The frontend reaches no manager port. The console backend's account is denied every write verb on every resource. The stream arrives unbuffered through the frontend. A message typed in the console returns to it and confirms the pending one |

### D15. The templates, and what was rejected

No single template covers a Go backend modulith, a browser shell with optional modules, and a theming contract. The change takes a template for each side and builds the rest.

**Console backend.** It takes the layering of `manager-modulith`, which is derived from `ardanlabs/service` (https://github.com/ardanlabs/service).

- The layers, the contract packages, the composition entry, the layering table and the import check all come from there.
- The same check and the same table format serve both roots, so there is one rule for the whole repository.

| Considered | Why not |
|---|---|
| Go modular monolith examples such as `mirfmaster/modular-monolith-go` and `kaynetik/modular-monolith-example` | Both assume a service that owns a database, with handler, service and repository layers. The console backend owns no state and sits over other systems |
| The starter kit's own layer names | Already rejected by `manager-modulith`, which renames them to match this repository's vocabulary |
| A different layout from the manager's | Two layouts in one repository, and two import checks |

**Console frontend.** A custom shell, a versioned SDK and a module manifest, with modules as lazy chunks behind the loader seam of D6. The shell, the SDK and the manifest are the change's own work.

| Considered | Link | Why not |
|---|---|---|
| Piral | https://github.com/smapiot/piral | It is the one ready shell with a module lifecycle. It brings its own module API, a feed service as a new component to run, and its own conventions on top of the looks. The look registry and the manifest already do its job here |
| single-spa | https://single-spa.js.org | Built to mix frameworks. The console is React only |
| Luigi | https://luigi-project.io | An iframe shell. It would isolate modules from the theme the change is introducing |
| Feature-Sliced Design | https://feature-sliced.design | A methodology for layers and slices. The module rule and the five extraction rules already cover that ground, and a second set of layer names would duplicate them |
| Import maps and web components | https://micro-frontends.tech/resources/tools-and-frameworks/ | Framework-neutral, but they give up the React and PatternFly components the console is built from |

**Module Federation.** The Vite plugin (https://github.com/module-federation/vite) is deferred, not rejected.

- A spike built a host and a remote against the console's own versions of React, PatternFly, the router and the query library. The seam of D6 is expected to take it.
- The spike did not run the result in a browser.
- A later change that needs a module released on its own cadence takes it up. It checks shared singletons, theme tokens and the embedded build first.

### D16. The frontend is nginx, the backend is renamed, the probe has a port

A live deployment of the split showed three things the first design got wrong.

**The frontend needs no Go.** A static application and a reverse proxy are what nginx is for, and the Go server (`internal/webserve`, `cmd/frontend`, the `embedui` build tag) was a second program to build, scan and patch for a job a configuration file does.

| Aspect | Decision |
|---|---|
| Image | `Dockerfile.frontend`: stage one builds and gzips the npm workspace, stage two is `nginxinc/nginx-unprivileged:alpine` with the bundle in `/usr/share/nginx/html` and `nginx.conf` as `conf.d/default.conf` |
| Why unprivileged | the chart runs the pod non-root on a read-only root filesystem, which stock `nginx:alpine` cannot do. The unprivileged image keeps its pid file and temp paths under `/tmp`, which the chart mounts as an `emptyDir` |
| Serving | `gzip_static`, a year of immutable cache for `/assets/`, `404` for a missing asset, `no-cache` for the entry page and `try_files` to `/index.html` |
| Environment | none. The Go server's `LISTEN_ADDR`, `CONSOLE_BACKEND_URL` and `UI_DIR` are gone |
| Library import | none. `internal/webserve` leaves `layering.json` with its group |

**One origin, so no CORS.** The browser talks to nginx alone.

- `location /api/` proxies server side to `http://agentops-console-backend:8080`.
- Buffering and caching are off, the read timeout is one hour and `Connection` is empty, so the live stream arrives as it is sent.
- The backend is never exposed by an Ingress and sets no CORS header.

**The rename.** The console is the product's own multi-role component, a channel adapter, a signal adapter and the browser backend.

- Its workload and Service are `agentops-console-backend`, symmetric with `agentops-console-frontend`.
- The adapter contract does not change: the routes, the derived token, the CR name as routing key and the credential projection are the same.

| Question | Decision |
|---|---|
| How does the manager know | the chart labels the console's `ChannelAdapter` `app.kubernetes.io/name: agentops-console`, and `AdapterWorkloadName` in the channels domain gives that label the fixed name. The CR's name stays configurable, because the label and never the name selects the rule |
| Why not the name | `console.name` is configurable and nginx names the backend statically, so the name could not carry the rule |
| The account and Role | named `agentops-console-backend` too, from one chart helper |
| The manager's NetworkPolicy | unchanged. It admits the pod by `app.kubernetes.io/name: agentops-adapter`, which the console backend carries. The `agentops.dev/adapter` rule is redundant beside it |
| Self-exclusion | `lib/selfexclude` gains the `agentops-console-` name prefix, so the console's own pods are never read as signals |

This is BREAKING. Anything that named `agentops-adapter-<console.name>` must name `agentops-console-backend`. The reconciler creates the new Deployment and Service and retires the old pair it owns, so an upgrade leaves no orphan behind.

**The probe.** The first frontend probed the page port with `tcpSocket`, and the live kubelet's probe was dropped on Cilium, so the pod crash-looped.

- The page port admits the release namespace and `consoleFrom`, and a node is no pod.
- The manager solves this with a probe port admitted with no `from`, and the frontend does the same.
- nginx serves a second listener on 8081 with one fixed answer at `/healthz`, the probes are `httpGet` on it and the policy admits it with no source.
- Probing `/` on the page port would have stayed behind the same policy.

**Trade-offs, stated.**

| Trade-off | Consequence |
|---|---|
| nginx resolves `agentops-console-backend` once, at start | the frontend does not start until the backend Service exists, and a recreated Service with a new cluster IP needs a frontend restart. The reconciler creates the Service within seconds, so a start before it is a brief restart and no outage. A runtime resolver would need the cluster's DNS address, which no portable value carries |
| `X-Forwarded-For` is now added | the Go proxy added none. The backend reads no client address, so nothing changes for identity |

Rejected:

| Alternative | Why not |
|---|---|
| Keep the Go server and add the probe port | it keeps a second program for a configuration file's job |
| A chart-rendered ExternalName or second Service holding the fixed name over `agentops-adapter-<console.name>` | two Services for one pod, and the rename the owner asked for would not exist |
| Pin `console.name` to `console` and name by it | breaks every install that renamed the console, for no gain over the label |

## Risks / Trade-offs

- **[A forged identity header reaches the console backend in a cluster with no policy enforcement]** → The risk exists today. The console backend's policy and the frontend's transparency are what this change adds. A shared secret is not possible while the frontend holds no token.
- **[console backend and frontend versions skew during a rolling upgrade]** A new console backend may list a module an old frontend lacks. → The shell skips a module it cannot load and names it. The chart pins both images, and they release with one version number by convention.
- **[One value in two Secrets]** The command credential lives in the manager's Secret and in the console `Channel`'s Secret. → A render test proves the copies equal, and `channel-output-only` task 7.3 is worded to match.
- **[An npm workspace root above the module directories]** → A spike in the first task confirms hoisting, the lockfile location and the Docker context before any module moves.
- **[Splitting the UI across packages changes a lot of imports]** → The boundary test and the standalone build catch a wrong import at once, and the unit tiers move with their code unedited.
- **[The reconciler may not clean up the old Service on a rollback]** The old Service `agentops-adapter-<name>` has the same name before and after, so it is reused. → Verify in the first task that a rollback leaves no orphan. If it does, the rollback step names the objects to delete.
- **[One directory builds two images]** → A new rule in `components.sh` with its own test, and the uniqueness assertion covers it.

## Migration Plan

This is an upgrade of the chart and nothing else. The order below is what an operator sees.

1. Archive `channel-output-only` and upgrade the manager and adapters to it first.
2. Apply the CRDs, as for every chart upgrade. This change adds none.
3. Upgrade the chart. The release then:
   - updates the `ChannelAdapter` to the console backend image, which rolls the one reconciler-owned Deployment and renames its Deployment and Service to `agentops-console-backend` (D16), now reachable only from the frontend
   - renders the frontend and its Service `agentops-console`, and points the Ingress at it
   - changes the console backend's NetworkPolicy to admit the frontend alone, and adds the frontend's policy
   - adds `commandToken` to the console's Secret
4. The UI token and the reader salt are unchanged, so no value an operator holds changes. The `Channel`, `SignalAdapter` and `SignalSource` keep their shape.
5. A values file that sets only retained keys renders what it rendered. `console.image` is ignored and `NOTES.txt` names the replacements. `console.defaultLook: classic` renders with a warning.

**What an operator may need to do.**

| Case | Action |
|---|---|
| Anything outside the chart that targets the old backend Service (a hand-written Ingress, a proxy, a port-forward) | point it at `agentops-console`, since the console backend now admits only the frontend |
| The old backend Deployment and Service the rename replaces | nothing by hand — the reconciler retires the pair it owns. The chart's old ServiceAccount, Role and RoleBinding are Helm-pruned |
| An authenticating proxy in the release namespace | nothing, the frontend admits the release namespace and `consoleFrom` as today |
| A value of `console.image` | remove it, and set the two new keys if it was a pin |
| `helm upgrade --reuse-values` from a release before the split | pass `console.backend.image` and `console.frontend.image` explicitly. The reused values carry no such keys, and the render refuses an empty image rather than deploying one |

**Rollback.** Roll the chart back to the previous release.

- The `ChannelAdapter` returns to the old image and the old policy.
- The chart-rendered frontend objects are removed with the release.
- The `commandToken` key in the console's Secret stays and does nothing.
- If a Deployment is left behind, delete it by name.

`CHANGELOG.md` states both the steps and the leftover.

## Open Questions

1. **Purpose text.** A delta cannot edit a Purpose. `console-adapter`, `console-application`, `console-deployment`, `console-ingress` and `console-chat-layout` need a hand edit at archive. The archive tool also keeps old scenario names, so a few keep a name that their new body outgrows.
2. **Does a rollback leave anything behind.** Settled by reading the reconciler, no cluster was run. The `ChannelAdapter` reconciler creates or updates the Deployment and the Service by the adapter's workload name — `agentops-console-backend` for the console, recognized by its product-component label, `agentops-adapter-<name>` for any other adapter — and replaces the whole pod template, so pointing `spec.image` back restores the old container and drops the env the new one added. It deletes nothing else. It removes the Service only when `spec.port` is cleared. It never touches a second Deployment, so the rollback step deletes by hand what the chart rendered beside it. That is the frontend Deployment and Service, the Ingress route to the frontend and any Secret or `NetworkPolicy` the frontend alone needed. The chart owns them, so a chart rollback removes them. A manual image pin does not. The `SignalAdapter` and its token are left in place and are harmless, since the old console already served both identities.
3. **The npm workspace.** Answered by a throwaway under `.pi/tmp`. Workspaces `["ui/*", "modules/*/ui"]` in `platform/console/package.json` install with one `package-lock.json` at that root, and `npm ci` and `npm run build -w <package>` both pass. Everything hoists into one root `node_modules` and each package is a symlink there, with no `node_modules` inside a package. The lockfile moves from `ui/` to the root, so the existing `ui/package.json` becomes the shell package and its lockfile is deleted. The Docker context stays the directory. Each variant has its own `<Dockerfile name>.dockerignore`, which BuildKit honours, and both variants built. The frontend copies the root and every workspace `package.json` first, then runs `npm ci`, because `npm ci` fails if a workspace manifest is missing. The backend ignores `ui/`, `modules/*/ui` and the npm files. The frontend ignores `*.go`, `go.mod` and `internal/`. Only `linux/amd64` was built here, the arm64 build stays with task 2.2.
4. **The import check's layer names.** Resolved. `.github/scripts/layering-check.py` now takes `--root`, which defaults to `platform/manager`, and reads `<root>/layering.json` unless `--table` names another. It runs `go list` in the root and reads the layer ranks, edges and group rules from the table. `platform/console/layering.json` is the second root's table, so nothing is left to generalise for the console's `source` layer and core group.
