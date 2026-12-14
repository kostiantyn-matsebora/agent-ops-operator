## Context

See `proposal.md` for the motivation. Two mechanisms draw icons today.

| Mechanism | Where | Reaches |
|---|---|---|
| The icon REFERENCE | `Pipeline.spec.icon`, resolved by `platform/console/ui/src/model/icon.ts` over `icons/builtin.ts` | a Pipeline's name, in both looks and the graph |
| The class GLYPH | `GLYPHS` and `NODE_STYLES` in `platform/console/ui/src/graph/shapes.tsx` | the graph and the Configuration pages |

Constraints that shape the approach:

- The manager publishes an icon string and interprets nothing
  (`pipeline_types.go`). That stays.
- An adapter CR carries no configuration (`adapters.md`). `configSchema` is
  the precedent for metadata on one.
- A build context is one directory (`structure.md`). No component can import
  another's icon list, so a shared list is a checked copy.
- Both looks draw from `model/` and a parity test holds them together.
- The site copies console artwork one way and never needs a Node build
  (`palette-and-mark.md`).
- `Conversation` and `Signal` are state-store records, not Kubernetes objects
  under every backend.

No prototype was made. Each built-in drawing is settled in the pull request,
by screenshot.

## Goals / Non-Goals

**Goals:**

- One resolver and one grammar, with no second per-kind table anywhere.
- A kind default that is a contract fact, the same on every surface.
- An adopter changes any authored object's icon with one field.
- A fresh install with only chart objects shows a specific icon on each.

**Non-Goals:**

- Icons for a component or infrastructure node naming no single domain
  object (manager, a shared runtime image, an external system). They keep
  their class glyphs. **Amended, 2026-12:** one naming exactly one domain
  object DOES wear it — see D-6's addendum.
- `ConversationInput` and `ControlPlaneProbe`. No surface shows either.
- A kind default on the wire. The manager never substitutes one.
- Telegram drawing kind defaults. Its menu keeps showing a declared icon or
  nothing.
- A per-kind override of the DEFAULT by chart value. An adopter overrides per
  object.
- ~~Third-party marks in the built-in set. `aops:` holds generic drawings
  only.~~ **Struck, 2026-12.** A shipped object now wears its product's own
  mark, redrawn — see D-8's second supersession. `aops:` still holds nothing
  a browser fetches: every mark in it ships inside the surface that draws it.

## Decisions

### D-1. The kind default is an `aops:` name, resolved like any other reference

Each kind's default is the reference `aops:<kind>`, in the built-in set beside
`aops:observe`. A surface resolves `declared ?? kindDefault(kind)` through the
one resolver.

| Alternative | Rejected because |
|---|---|
| Keep the graph's glyph table as the default | two drawing systems, which is the problem being removed |
| A CRD schema default on `spec.icon` | the API server writes it INTO the object, so a later change of default moves no existing object, and `Conversation`/`Signal` have no schema to default under the `nats` backend |
| The manager fills the default before publishing | the manager would interpret the field, and every text surface would start showing one emoji on every menu entry |

The thirteen names are the kind's singular in kebab case: `aops:pipeline`,
`aops:agent-profile`, `aops:mcp-toolset`. `aops:agent` already exists and
means "the agent answered", so no kind takes it.

### D-2. The field is copied onto ten specs, not embedded

`Icon string` with the same `MaxLength=256` marker goes on each spec. The doc
comment on `PipelineSpec.Icon` stays the full statement and the other ten
point at it.

A shared embedded struct was rejected. `docs-generate.py` reads each spec's
own field comments for the `crd-fields` blocks, and an inlined struct would
publish one comment written for no kind in particular.

### D-3. `Conversation` and `Signal` carry no field and inherit at draw time

Nobody authors either kind. The console resolves a conversation's icon from
its `pipelineRef` provenance and a signal's from its source, live.

Snapshotting the icon onto the Conversation was rejected. Refs are
snapshotted so privilege cannot move mid-flight, and an icon carries no
privilege. A live lookup means a re-iconed Pipeline re-icons its history,
which is what a viewer expects of a label.

A Coordinator MEMBER conversation records a parent, not a Pipeline. It wears
the Conversation kind's default in this change.

### D-4. The console delivers the declared string for every kind

`platform/console/configapi.go`'s `iconOf` reads `spec.icon` only for
`pipelines`. It becomes kind-blind, and the declared string rides on:

- every inventory row and detail
- every reference a detail lists, so a chip needs no second request
- every topology node of a CRD kind
- one `(kind, name) → icon` map on the existing vocabulary-shaped fetch, for
  surfaces that hold only a name (a conversation row, a signal card)

The console service sends the DECLARED string. The kind default is applied in
`model/`, once, so the service stays as uninterpreting as the manager.

**Amended, 2026-12 (D-11).** `model/`'s own resolution stays the declared
string, unchanged. What changed is what an `image` resolution now POINTS AT
for the two non-`aops:` reference forms: never a third party directly, always
the manager's stored copy, served through the console's own origin. See D-11.

### D-5. One model lookup, one component per look

| Piece | Lives in | Does |
|---|---|---|
| `kindIcon(kind)` | `model/` | the default table |
| `useEntityIcon()` | `model/` | `(kind, name?) → reference`, declared or default, including the two inheriting kinds |
| `resolveIcon(ref, fallback)` | `model/icon.ts` | gains the fallback for an unknown built-in name |
| `EntityIcon` / `EntityName` | each look | draws it, with the look's own `Icon` |

`usePipelineIconLookup` and `PipelineName` become the `pipelines` case of
these and are removed. A boundary test already keeps looks from reaching past
`model/`. The parity test gains a case walking every kind.

An image that fails to LOAD is only known after the fact, so the look's
`Icon` swaps to the kind default on the image's error event.

### D-6. The graph keeps its outlines and loses its CRD-kind glyphs

`NODE_STYLES` keeps `shape` and `label` for every class. The `glyph` field
becomes optional and stays only on component and infrastructure classes.

`Canvas.tsx` already draws a declared Pipeline icon in a box of half-side
`ICON_HALF`, inside every outline's `CLEARANCE`. A CRD-kind node now always
takes that path. `shapes.test.ts` keeps checking the remaining glyphs and
gains a check that the icon box fits each CRD kind's outline.

**Trade-off.** Built-in icons are filled 24-unit paths and the remaining
glyphs are stroked. The graph already mixes them wherever a Pipeline declares
an icon. The kind drawings are made with that in mind and checked by
screenshot at graph scale.

**Amended, 2026-12: a component/infrastructure node wears a domain icon
too, when it names exactly one.**

A component's `implements` already lists the Model-view ids it folds.
`signal-adapter/alertmanager` implements `signaladapters/alertmanager`. A
pod running it inherits the same id through its own component.

| `implements` resolves to | Node draws |
|---|---|
| exactly one id with an icon in `topo.nodes` | that icon, in place of the class glyph |
| zero, or two or more (a shared image) | the class glyph, unchanged |

`graph/views/components.ts`'s `implementedIcon` does the lookup. It sets
the node's `.icon`, and `Canvas.tsx`/`Panel.tsx` (both looks) draw it: the
gate moves from `style.glyph` alone to `style.glyph && !node.icon`.

No new lookup. The icon comes from the SAME `topo.nodes[].icon` the Model
view already reads, cross-referenced by id. A Components/Infrastructure
node and its Model-view counterpart never draw two different things.

### D-7. The built-in set is a closed list with three checked copies

| Copy | Holds | Role |
|---|---|---|
| `platform/console/ui/src/icons/builtin.ts` | name → path | the SOURCE |
| `channels/telegram/vocabulary.go` `builtinEmoji` | name → emoji | a text surface's rendering |
| `docs/assets/css/agentops.css` `.ao-icon-*` | kind name → mask | the site's copy, kinds only |

A new script, `.github/scripts/icon-set-check.py`, reads all three and the
name list in the `entity-icons` contract page. It fails on a name missing
from the console or Telegram, and on a kind whose site mask differs from the
console's path. It runs in `ci.yml` and in `.github/tests/run.sh`.

**Amended, 2026-12.** D-8's second supersession changes neither the three
copies nor this one script. Only two things move:

- The LIST grows, with every new product-mark name. A role badge carries no
  name of its own, so it never adds one.
- The DRAWING under each existing chart-object name changes.

Generating the site block from the console set was considered and deferred.
The check gives the same guarantee without a new generator.

The site block is rewritten by hand from the new filled paths in this change.

### D-8. Chart objects declare `aops:` icons from values, one per object, none shared

**Superseded, 2026-12.** The role-shared table below is gone.

- It gave a whole GROUP of objects one icon — "an observing route,
  capability or read toolset".
- That let a fresh coordinator-mode install show five `MCPToolset`s all
  drawing `aops:observe`.
- It let seven `AgentProfile`s all draw `aops:agent-profile` too.
- Caught by review against a real install, PR #596's two review comments.

**The new rule:** a shipped object on its kind default, or sharing an icon
with another shipped object, is a failure. The kind default is the
fallback for a USER-created object with no icon. It is never for anything
the chart itself renders.

Every template rendering an authored kind still gains `icon:` under `spec`,
read from a value next to that object's `name` value, following
`pipelines.observe.icon`. The shipped default is never empty.

It is now always one of the 59 names below. Never a kind default. Never a
name two chart objects both carry.

**Second correction, 2026-12.** A base-per-lane shape plus a corner badge
still held the per-object rule above.

Review against a live install found it unreadable as what the object
is: a hex outline with a dot reads as "a kind, decorated," never as
"Kubernetes, observing."

The base must BE the product, never a shape standing in for it.

**The drawing is now a product BASE plus a role BADGE:**

| Piece | Is |
|---|---|
| Base, one per PRODUCT | a redrawn, single-colour silhouette of that product's own mark, simplified to the console's existing style — 24-unit, `currentColor`, no per-theme variant. NEVER a copy of the vendor file under `docs/assets/img/logos/`, which stays unaltered for the site's own separate, referential use (`palette-and-mark.md`) |
| Badge, one per role, the existing 8x8 bottom-right corner | the object's own KIND drawing (the thirteen kind defaults, already settled and screenshot-verified), shrunk to the corner |
| A product's second object of the SAME kind | splits further by the access level its name already carries — the `observe`/`user` one keeps the bare kind badge, the `operate`/`admin`/`ops` one adds the `aops:operate` wrench stroke beside it |
| The one pair with no access-level split to borrow | `k8s-observe-pipeline`, the demo showcase. It is always a Pipeline, renders only under coordinator mode, and carries its own name so it never collides with the `k8s-observe` AgentCapability. Both are observe-level. A new badge, `demo`: a small sparkle, since it is a second INSTALLATION of a role, not a second role |

No two of the 59 names share a (base, badge) pair. The base alone
separates every object across products.

The badge, plus its access-level split, separates every object within
one product.

A reader sees the product first, since the base dominates the 24-unit
box, and the role second — still legible at 14px, the same corner
geometry the first supersession already proved.

**Each base is also its own standalone built-in name**, a fifth group
beside the per-object identities, since a product's mark is useful on its
own, not only composed with a badge:

| Product | Standalone name | Base captures |
|---|---|---|
| Kubernetes | `aops:k8s-mark` | the helm/wheel already drawn for `aops:kubernetes` |
| Home Assistant | `aops:home-assistant-mark` | the house, with the project's own rounded roof-notch |
| Prometheus | `aops:prometheus-mark` | the torch-flame mark |
| Alertmanager | `aops:alertmanager-mark` | a bell, redrawn in Alertmanager's own silhouette — never the generic `aops:alert` bell |
| Pulse | `aops:pulse-mark` | the heartbeat trace |
| Telegram | `aops:telegram-mark` | the paper plane |
| Claude | `aops:claude-mark` | Anthropic's sunburst mark, simplified to straight rays |
| Pi | `aops:pi-mark` | the lowercase π glyph |
| Ollama | `aops:ollama-mark` | a llama's head with upright ears, redrawn |
| Copilot | `aops:copilot-mark` | the rounded visor with its two eye slots, redrawn |
| Claude CLI | `aops:claude-mark` | the same base as Claude. It is the same vendor's mark, told apart by its own role badge, so it needs no mark of its own |
| agent-ops itself | `aops:agent-ops-mark` | this project's own mark (`Logo.tsx`'s circle and pipeline arrow), simplified to share the box with a corner badge |

A role badge needs no name of its own, same as the first supersession's
badges never had one. It is always the object's own kind drawing, already
named, shrunk into the corner of that product's mark.

| Product | Icon names, each with the kind of object it is for |
|---|---|
| Kubernetes | `k8s-observe`/`k8s-operate`/`k8s-observe-pipeline` (AgentCapability/Pipeline), `k8s-engineer` (AgentProfile), `k8s-api` (MCPConfig), `k8s-observability`/`k8s-admin-toolset` (MCPToolset), `k8s-events` (SignalAdapter), `cluster-events` (SignalSource) |
| Home Assistant | `ha-control`/`ha-ops` (AgentCapability), `ha-user`/`ha-operator` (AgentProfile), `ha-api`/`ha-admin-api` (MCPConfig), `ha-observability`/`ha-actions`/`ha-admin-toolset` (MCPToolset), `home-assistant-signal` (SignalAdapter), `ha-logs` (SignalSource) |
| Prometheus | `prometheus-api` (MCPConfig), `prometheus-observability` (MCPToolset) |
| Alertmanager | `alert-triage` (AgentCapability), `alert-investigator-profile` (AgentProfile), `alertmanager` (SignalAdapter), `alert-source` (SignalSource) |
| Pulse | `pulse-observer-capability`/`pulse-operator-capability` (AgentCapability), `pulse-observer-profile`/`pulse-operator-profile` (AgentProfile), `pulse-observer-mcp`/`pulse-operator-mcp` (MCPConfig), `pulse-observability`/`pulse-admin-toolset` (MCPToolset), `pulse-signal` (SignalAdapter), `pulse-alerts` (SignalSource) |
| Telegram | `telegram-channel` (Channel), `telegram-adapter` (ChannelAdapter), `telegram-signal` (SignalAdapter), `telegram-source` (SignalSource) |
| Claude | `claude-runtime` (AgentRuntime) |
| Claude CLI | `claude-cli-runtime` (AgentRuntime) |
| Ollama | `ollama-runtime` (AgentRuntime) |
| Copilot | `copilot-runtime` (AgentRuntime) |
| Pi | `pi-runtime` (AgentRuntime) |
| agent-ops itself | `coordinator-profile`/`reaper-profile` (AgentProfile), `reaper-capability` (AgentCapability), `default-runtime` (AgentRuntime), `console-channel` (Channel), `console-adapter` (ChannelAdapter), `console-signal`/`reaper-cron` (SignalAdapter), `console-source`/`reaper-sweep` (SignalSource), `coordinator-root` (Coordinator), `coordinate-config` (MCPConfig), `agentops-edit`/`agentops-observe` (MCPToolset) |

| Object (kind) | New icon |
|---|---|
| `alert-triage` (AgentCapability) | `aops:alert-investigate` |
| `ha-control` (AgentCapability) | `aops:ha-control` |
| `ha-ops` (AgentCapability) | `aops:ha-ops` |
| `k8s-observe` (AgentCapability) | `aops:k8s-observe` |
| `k8s-operate` (AgentCapability) | `aops:k8s-operate` |
| `pulse-observer` (AgentCapability) | `aops:pulse-observer-capability` |
| `pulse-operator` (AgentCapability) | `aops:pulse-operator-capability` |
| `reaper` (AgentCapability) | `aops:reaper-capability` |
| `agentops-coordinator` (AgentProfile) | `aops:coordinator-profile` |
| `alert-investigator` (AgentProfile) | `aops:alert-investigator-profile` |
| `ha-operator` (AgentProfile) | `aops:ha-operator` |
| `ha-user` (AgentProfile) | `aops:ha-user` |
| `k8s-engineer` (AgentProfile) | `aops:k8s-engineer` |
| `pulse-observer` (AgentProfile) | `aops:pulse-observer-profile` |
| `pulse-operator` (AgentProfile) | `aops:pulse-operator-profile` |
| `reaper` (AgentProfile) | `aops:reaper-profile` |
| `claude` (AgentRuntime) | `aops:claude-runtime` |
| `claude-cli` (AgentRuntime) | `aops:claude-cli-runtime` |
| `ollama` (AgentRuntime) | `aops:ollama-runtime` |
| `copilot` (AgentRuntime) | `aops:copilot-runtime` |
| `default` (AgentRuntime) | `aops:default-runtime` |
| `pi` (AgentRuntime) | `aops:pi-runtime` |
| `console` (Channel) | `aops:console-channel` |
| the Telegram surface Channel | `aops:telegram-channel` |
| `k8s-observe-pipeline` (Pipeline, demo showcase) | `aops:k8s-observe-pipeline` |
| `console` (ChannelAdapter) | `aops:console-adapter` |
| `telegram` (ChannelAdapter) | `aops:telegram-adapter` |
| `console` (SignalAdapter) | `aops:console-signal` |
| `telegram` (SignalAdapter) | `aops:telegram-signal` |
| `console` (SignalSource) | `aops:console-source` |
| the Telegram surface SignalSource | `aops:telegram-source` |
| the chart-rendered `Coordinator` | `aops:coordinator-root` |
| `aops-coordinate` (MCPConfig) | `aops:coordinate-config` |
| `ha-admin-api` (MCPConfig) | `aops:ha-admin-api` |
| `ha-api` (MCPConfig) | `aops:ha-api` |
| `k8s-api` (MCPConfig) | `aops:k8s-api` |
| `prometheus-api` (MCPConfig) | `aops:prometheus-api` |
| `pulse-observer-mcp` (MCPConfig) | `aops:pulse-observer-mcp` |
| `pulse-operator-mcp` (MCPConfig) | `aops:pulse-operator-mcp` |
| `agentops-edit` (MCPToolset) | `aops:agentops-edit` |
| `agentops-observe` (MCPToolset) | `aops:agentops-observe` |
| `ha-actions` (MCPToolset) | `aops:ha-actions` |
| `ha-admin` (MCPToolset) | `aops:ha-admin-toolset` |
| `ha-observability` (MCPToolset) | `aops:ha-observability` |
| `k8s-admin` (MCPToolset) | `aops:k8s-admin-toolset` |
| `k8s-observability` (MCPToolset) | `aops:k8s-observability` |
| `prometheus-observability` (MCPToolset) | `aops:prometheus-observability` |
| `pulse-admin` (MCPToolset) | `aops:pulse-admin-toolset` |
| `pulse-observability` (MCPToolset) | `aops:pulse-observability` |
| `alertmanager` (SignalAdapter) | `aops:alertmanager` |
| `home-assistant` (SignalAdapter) | `aops:home-assistant-signal` |
| `k8s-events` (SignalAdapter) | `aops:k8s-events` |
| `pulse` (SignalAdapter) | `aops:pulse-signal` |
| `reaper-cron` (SignalAdapter) | `aops:reaper-cron` |
| `alerts` (SignalSource) | `aops:alert-source` |
| `cluster-events` (SignalSource) | `aops:cluster-events` |
| `ha-logs` (SignalSource) | `aops:ha-logs` |
| `pulse-alerts` (SignalSource) | `aops:pulse-alerts` |
| `reaper-sweep` (SignalSource) | `aops:reaper-sweep` |

`agentops-coordinate` (MCPToolset, `aops:tools`), `agentops-shell`
(MCPToolset, `aops:terminal`) and `agentops-websearch` (MCPToolset,
`aops:search`) were already unique across the install and keep their
existing icon unchanged.

`aops:webhook` and `aops:events` stay for adopters' own sources. No shipped
object uses them.

The render test's "every bundle on" fixture is EXPANDED alongside this.

- It used to leave every bundle's admin/MCP sub-route off. That is exactly
  what hid this bug from the render test in the first place.
- It now also enables `kubernetes.allowMutations`,
  `prometheus.mcp`/`mcpServers`, `home-assistant.adminMcp`/`adminMcpServer`,
  `pulse.mcp.*.credentials` plus `pulse.mcpServer`, and `reaper.enabled`, in
  both wiring modes.
- It fails on an authored-kind object with no `spec.icon`, a non-`aops:`
  reference, or a name outside the set, same as before.
- It now also fails on a chart object sitting on its kind default, or two
  chart objects sharing an icon.

### D-9. The site names a kind's icon in data, the theme draws it

- A card keeps `{: .ao-icon-<kind>}`. The class names move to the contract's
  kebab names, and the nine existing ones are renamed in `docs/index.md`.
- A navigation entry gains `kind: <kind>` in `_data/nav.yml`. The sidebar
  include renders the mask class. `icon:` stays for third-party marks.
- A spec page names its kind in front matter, and the layout draws the icon
  in the title.

### D-10. `Icon` is declared once, on `AgentCapabilitySpec`, not copied onto `PipelineSpec` or `CoordinatorSpec`

`PipelineSpec` and `CoordinatorSpec` both embed `AgentCapabilitySpec` inline
(`json:",inline"`) already, sharing every capability-execution field by
promotion with no redeclaration. `PipelineSpec.Icon` predates this change as
a directly-declared field. Giving `AgentCapabilitySpec` its own `Icon` (owed
to the standalone `AgentCapability` kind) would then exist twice under the
same `icon` JSON key for anything embedding it.

`controller-gen` does not apply Go's shallower-field-wins shadowing rule when
it flattens an inline-embedded struct's schema into the host's. It merges
both into one `allOf`-wrapped property and keeps the embedded struct's
description, producing a wrong, duplicated CRD schema entry — found live
while regenerating `chart/crds/agentops.dev_pipelines.yaml` and
`..._coordinators.yaml` under 1.2.

| Alternative | Rejected because |
|---|---|
| Accept the merged/duplicated schema as a cosmetic `controller-gen` quirk | ships a wrong field description in a published CRD, forever, for a problem with a clean fix |
| Split `AgentCapabilitySpec` into a core type plus an icon-carrying wrapper for the standalone kind only | a larger refactor than this field earns, touching `InlineCapability()` and every caller of the shared type |

`Icon` is declared exactly once, on `AgentCapabilitySpec`, carrying the full
canonical doc comment, moved from `PipelineSpec.Icon` with its content
unchanged apart from naming the three holders.

`PipelineSpec` and `CoordinatorSpec` declare no `Icon` field of their own.
`pipeline.Spec.Icon` and `coordinator.Spec.Icon` stay valid, unchanged
accessors through the existing promotion, exactly as `pipeline.Spec.ProfileRef`
already is. The other eight specs' short comments point at
`AgentCapabilitySpec.Icon`, not `PipelineSpec.Icon` — the field's true,
textually-declared location.

One consequence: `chart/crds/agentops.dev_pipelines.yaml` changes under this
change after all, despite 1.2 expecting it untouched — the field's
description text moves, not its shape (still optional, still
`maxLength: 256`, still `string`).

### D-11. A non-`aops:` icon is fetched once by the manager, never by a browser

The grammar keeps its three forms. Only the first resolves with no network
reach.

| Form | Resolves |
|---|---|
| `aops:<name>` | the built-in set, bundled in every surface, unchanged |
| `<set>:<name>` | the configured icon service's template, fetched by the MANAGER now, not the browser |
| `https://…` | fetched by the manager, literally |

**Library first.** The library is the built-in set plus every reference
already stored. A fetch runs only for a reference the library does not
hold yet.

**Keyed on the reference string**, so ten objects naming `mdi:kubernetes`
cost one fetch, whichever object's write reaches it first.

An UPDATE that changes `spec.icon` to a reference the library does not
hold fetches again. Shipped or not — a shipped object just never names
one, by D-8.

**Trigger:** an authored object's create or update. The six kinds with
their own reconciler (`structure.md`'s table) fetch from it directly.

The five pure-spec kinds (`AgentCapability`, `AgentProfile`, `AgentRuntime`,
`MCPToolset`, `MCPConfig`) gain a small shared controller instead, one
`Reconcile` parameterized by GVK, since none has a reconcile loop today.

**The request is narrow:**

| Rule | Value |
|---|---|
| `Accept` header | `image/svg+xml, image/png, image/webp, image/jpeg, image/gif` only |
| Accepted response | `Content-Type` one of those five, whatever the extension claimed |
| Size cap | `global.agentops.iconFetch.sizeCapBytes`, default 256 KiB, enforced while reading, not after |
| Timeout | `global.agentops.iconFetch.timeoutSeconds`, default 5s, per attempt |
| Redirects | followed up to 3 hops, each re-checked against every rule below |
| Hosts | `global.agentops.iconFetch.serviceTemplate` (default `https://api.iconify.design/{prefix}/{name}.svg`, replacing the browser-global `AGENTOPS_ICON_SERVICE` the Risks section named and moving it server-side) for a named set, or whatever host a declared URL names |
| On/off | `global.agentops.iconFetch.enabled`, default `true` — `false` leaves every non-`aops:` reference on its kind default, no outbound reach at all |
| SSRF floor | the resolved IP, every hop, refused if private, loopback or link-local (RFC 1918, 127/8, 169.254/16, their IPv6 equivalents) |
| SVG | sanitized — no `<script>`, no external reference (`xlink:href`, `<image>`, CSS `url()`), before it is stored or served |

**Storage.** A new `IconLibrary` entry in `internal/state`'s `Stores`
inventory, one more field conformance already walks by construction:

```go
// Icon is a fetched icon's validated body.
type Icon struct {
	ContentType string
	Data        []byte
	FetchedAt   time.Time
}

// IconLibrary stores a fetched icon, keyed by the reference that named it.
// An aops: reference never reaches it — it resolves from the bundled set.
type IconLibrary interface {
	Put(ctx context.Context, ref string, icon Icon) error
	Get(ctx context.Context, ref string) (Icon, error)
}
```

Not the existing `Blobs`. That type is the out-of-line body of a queued
INPUT (`ConversationName`, `Type`, a string `Payload`) — shaped for one
conversation's own record, never for bytes keyed by an arbitrary external
reference and shared across every object that names it.

**On failure:** keep the last good copy under that reference. With none,
the surface draws the kind default.

An attempted fetch, success or failure, sets one `IconFetched` Condition
on the object. The object's reconcile never blocks on it — an icon is
cosmetic.

**Amended, 2026-12: moving off a fetched reference clears the
Condition.** An `aops:` reference, or an empty one, needs no fetch. The
object's `IconFetched` Condition must go with it.

Found live (task 23.4): a SignalSource stuck on `FetchFailed` kept that
Condition forever once `spec.icon` was fixed back to `aops:`. Every
reconciler only ever SET the Condition, never removed it.

`internal/controller/iconsync.go`'s `iconChanged`/`applyIcon` now decide
and carry this out. Every reconciler listed above calls through them
instead of its own `SetStatusCondition`.

**Serving.** The console never fetches a third party for an icon, same as
today. `GET /state/icons?ref=` joins the manager's existing `/state/*`
surface (`invariants.md`'s "the state store has exactly two doors").

**Query parameter, not a path segment — measured, not a style choice.** A
URL reference carries its own `//`.

`net/http`'s `ServeMux` cleans a request path before matching it against
ANY pattern, `{ref...}` included. It collapses that `//` and redirects
instead of ever reaching the handler.

A query string is never path-cleaned. `?ref=` is the one form that
carries a URL reference whole.

`platform/console/configapi.go` points a non-`aops:` `image` resolution at
it instead of the third party directly. `model/icon.ts`'s `resolveOnce`
keeps WHEN it returns `{ kind: 'image', src }` — only `src` itself moves.

| Alternative | Rejected because |
|---|---|
| Keep the browser fetching `<set>:<name>` and URLs directly | every viewer's browser reaches a third party per page load, for the SAME reference, and an air-gapped console draws nothing for anything but `aops:` |
| A sidecar or a separate service for the fetch | the manager already owns every outbound reach this project allows itself to make (`platform/egress-proxy/`'s posture is the AGENT's egress, a different wall) and already owns the state store the result belongs in |

### D-12. A product mark's licence is recorded once, beside the mark

Each redrawn `aops:` product mark gets one line in `platform/console/ui/src/icons/builtin.ts`'s
header comment: which product it names, and that it is REDRAWN — not
copied — so no upstream licence applies to the path data itself.

A product's NAME and recognizable silhouette are still that product's
trademark. The comment states nominative use is intended: naming the
product one speaks to, never claiming endorsement by it — the same
sentence `docs/assets/img/logos/README.md` already carries for the site's
own, separately-sourced, unaltered copies.

`docs/security.md` gets one new row for D-11's fetch, and `docs/configuration.md`
gets the new `global.agentops.iconFetch.*` chart values (`enabled`,
`serviceTemplate`, `sizeCapBytes`, `timeoutSeconds`), replacing the console's
own browser-global `AGENTOPS_ICON_SERVICE`.

## Risks / Trade-offs

- [Thirteen distinct, legible 24-unit drawings are hard at 14px] → draw them
  first, screenshot each at list and graph scale in both themes, before
  wiring any surface.
- [More fields can name a public icon set] → **superseded by D-11, 2026-12.**
  The fetch moved from every viewer's browser to one manager-side fetch per
  reference. `AGENTOPS_ICON_SERVICE` moved with it. The chart still ships
  `aops:` only, so no shipped install ever fetches.
- [A URL icon is a tracking pixel an object author controls] → already true
  of `Pipeline.spec.icon`. Authoring any of these kinds needs write access to
  the control namespace. Recorded in `docs/security.md`.
- [The manager now dials an address an object author chose, which is a new
  outbound reach for it to have] → D-11's SSRF floor, size cap and timeout
  bound it. `docs/security.md` records it as a new "also open" trust
  boundary: authoring an object already needed control-namespace write
  access, same as the URL-tracking-pixel risk above.
- [A stored icon grows the state store forever] → capped at 256 KiB each,
  keyed on the reference, so re-declaring the same `mdi:kubernetes` on a
  hundred objects costs one entry, not a hundred. No eviction in this
  change — an Open Question below.
- [A redrawn product mark drifts from the real one, or reads as an
  endorsement] → `docs/security.md`'s cousin concern. D-12's licence note
  states nominative use, and the drawing is settled by screenshot against
  the vendor's own mark in `docs/assets/img/logos/`, same review gate as
  every other built-in drawing.
- [Every console view changes, so every screenshot and the demo change] →
  regenerate both in the documentation section.
- [An icon on every row adds visual noise] → one size, the text colour, no
  fill of its own. The classic look's dense tables are checked by screenshot.
- [The mocked browser fixtures and `e2e-live` selectors key on text that now
  has a sibling element] → icons are `aria-hidden` and add no text, so role
  and name queries hold.
- [Renaming the site's `.ao-icon-*` classes breaks a page that still uses an
  old name, silently] → the check script also fails on an `.ao-icon-` class
  used in a page and absent from the stylesheet.

## Migration Plan

1. `kubectl apply -f chart/crds/` before the upgrade, as for every CRD change.
   Skipped, the new fields prune silently and every object shows its kind
   default.
2. Upgrade. Existing objects with no `icon` draw their kind default.
3. Rollback is the previous chart. The older console ignores the fields.

## Open Questions

- Whether a later change generates the site's icon block from the console
  set, replacing the check in D-7.
- Whether a member conversation should wear the icon of the capability or
  Coordinator it was invoked as. It needs no contract change to add later.
- Whether `IconLibrary` needs eviction once an adopter stops declaring a
  reference. Unbounded growth is slow (one entry per distinct reference,
  not per object), so this change ships with none.
