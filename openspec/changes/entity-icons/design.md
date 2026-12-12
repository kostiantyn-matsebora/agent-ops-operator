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

- Icons for component and infrastructure classes (manager, pod, gateway,
  sidecar, model). They are not domain entities and keep their glyphs.
- `ConversationInput` and `ControlPlaneProbe`. No surface shows either.
- A kind default on the wire. The manager never substitutes one.
- Telegram drawing kind defaults. Its menu keeps showing a declared icon or
  nothing.
- A per-kind override of the DEFAULT by chart value. An adopter overrides per
  object.
- Third-party marks in the built-in set. `aops:` holds generic drawings only.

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

It is now always one of the 56 names below. Never a kind default. Never a
name two chart objects both carry.

**The drawing itself is a domain BASE plus a role BADGE**, so a family that
shares a lane (the five Home Assistant objects, the eight `operate`-flavoured
objects) stays visually related while every member stays distinct:

| Piece | Is |
|---|---|
| Base (12, one per lane) | `hex` (Kubernetes), `house` (Home Assistant), `tri` (alert), `bubble` (chat surface), `dart` (send surface), `bolt` (Pulse), `card` (profile), `chip` (runtime), `fork` (coordinator), `plug` (MCP config), `clock` (scheduled), `rack` (generic toolset) — each confined to the top-left of the 24-unit box |
| Badge (8, one per role within a lane) | `dot`, `square`, `tri-up`, `diamond`, `plus`, `tri-down`, `bars`, `star` — each an 8x8 mark in the bottom-right corner |
| Pairing | no two of the 56 names share a (base, badge) pair, so every drawing is visually distinct, not just string-distinct |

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
it flattens an inline-embedded struct's schema into the host's: it merges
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

## Risks / Trade-offs

- [Thirteen distinct, legible 24-unit drawings are hard at 14px] → draw them
  first, screenshot each at list and graph scale in both themes, before
  wiring any surface.
- [More fields can name a public icon set, so more browser fetches to a third
  party] → unchanged posture: the fetch happens only when an object declares
  one, `AGENTOPS_ICON_SERVICE` redirects or disables it, the chart ships
  `aops:` only, and `docs/security.md` restates the reach.
- [A URL icon is a tracking pixel an object author controls] → already true
  of `Pipeline.spec.icon`. Authoring any of these kinds needs write access to
  the control namespace. Recorded in `docs/security.md`.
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
