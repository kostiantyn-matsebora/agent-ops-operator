## Why

Only a `Pipeline` can declare an icon, and only a Pipeline's name wears one.
Every other kind is drawn by a second, unrelated mechanism: a hard-coded
glyph table in the topology graph.

- It reaches the graph and the Configuration pages and nowhere else.
- Two pairs of kinds share a glyph.
- An adopter cannot change any of them.
- Most of the console names objects in bare text.

A viewer should recognise what a name IS before reading it, on every surface,
by one rule.

## What Changes

- **One icon mechanism for every kind.** The Pipeline's reference grammar
  (`aops:<name>`, `<set>:<name>`, a URL, an emoji) becomes the only way an
  icon is stated, for a kind and for an object alike.
- **Every kind the console shows has a DEFAULT icon, stated in the contract.**
  Thirteen kinds, thirteen distinct `aops:` names. The default is part of the
  specification, never a surface's own choice.
- **Every authored kind gains an optional `spec.icon`**, the field `Pipeline`
  already has. An object that declares one wears it, and an object that
  declares none wears its kind's default.

  | Gains `spec.icon` | Already has it | Never declares one |
  |---|---|---|
  | `Coordinator`, `AgentCapability`, `AgentProfile`, `AgentRuntime`, `Channel`, `ChannelAdapter`, `SignalSource`, `SignalAdapter`, `MCPToolset`, `MCPConfig` | `Pipeline` | `Conversation`, `Signal` |

- **A `Conversation` and a `Signal` INHERIT.** Nobody authors either. A
  conversation wears the icon of the Pipeline or Coordinator that originated
  it, and a signal wears its SignalSource's.
- **The built-in `aops:` set grows** to hold the thirteen kind defaults and the
  generic names the charts need. It stays a closed, named list that every
  drawing surface carries in full.
- **The graph's per-kind glyph table is retired for CRD kinds.** A graph node
  of a CRD kind draws its resolved icon through the same resolver as every
  other surface. A component or infrastructure node (manager, pod, gateway)
  keeps its class glyph only when it names no single domain object.
  **Amended, 2026-12:** one that names EXACTLY ONE — a signal-adapter pod
  running a named `SignalAdapter`, an MCP server backing a named `MCPConfig`
  — wears that object's resolved icon instead, same box as a CRD-kind node.
- **The console draws the icon wherever it names an object or a kind**, in
  both looks: navigation, Configuration, reference chips and crumbs, the
  conversation list and thread, signal cards and Signal routing, Overview,
  Queues, New conversation, the vocabulary and the topology.
- **A reference that cannot be drawn falls back to the kind default.** Today
  it draws nothing. Nothing fails over an icon, as before.
- **Every object a chart renders declares its icon**, as an `aops:` reference
  set from a value. A render test refuses a chart object without one.
- **The vocabulary publishes a Coordinator's declared icon**, as it publishes
  a Pipeline's.
- **The documentation site shows the same icons**: on each kind's spec page,
  in the navigation and wherever a page presents a kind. The site's copy of
  the set is checked against the console's, so the two cannot drift.

Nothing is breaking. A manifest with no `icon` renders as its kind's default.

## Capabilities

### New Capabilities

- `entity-icons`: the icon reference grammar, the closed built-in set, each
  kind's default, the optional `spec.icon` field, how a Conversation and a
  Signal inherit, what the manager does with the string (nothing), and the
  rule that every chart-rendered object declares one.
- `console-entity-icons`: where the console draws an entity's icon, how it
  resolves and falls back, and that both looks and the graph agree.

### Modified Capabilities

- `channel-adapter-contract`: a vocabulary entry of kind `coordinator` carries
  the Coordinator's declared icon. An adapter draws what its transport can and
  owes nothing for the rest.
- `docs-site`: kind icons are a named site component, copied from the
  console's built-in set and checked against it.
- `crd-spec-pages`: each kind's spec page and its navigation entry carry the
  kind's default icon.

## Impact

**Code**

| Area | Change |
|---|---|
| `platform/manager/api/v1alpha1/` | `Icon` on ten more specs, regenerated deepcopy and `chart/crds/` |
| `platform/manager/internal/chat/vocabulary.go` | a Coordinator entry carries its icon |
| `platform/console/*.go` | every inventory row, detail, reference and topology node carries the declared icon, for every kind |
| `platform/console/ui/src/icons/`, `model/` | the grown built-in set, the kind-default table, one entity-icon lookup |
| `platform/console/ui/src/graph/` | CRD-kind glyphs removed from `shapes.tsx`, nodes draw the resolved icon |
| `platform/console/ui/src/looks/{classic,workspace}/` | every surface that names an entity |
| `channels/telegram/vocabulary.go` | an emoji for every new built-in name |
| `chart/`, `chart/charts/*` | an `icon` value and field on every rendered object, a render test |
| `docs/assets/css/agentops.css`, `docs/_includes/`, `docs/_data/nav.yml` | the site's copy of the set, the navigation marks |
| `.github/scripts/` | the check that the console set, the Telegram map and the site copy name the same icons |

**Reference docs made untrue**

- `docs/concepts.md`: the kind list gains each kind's default icon and the
  `spec.icon` field.
- `docs/crds/*.md`: eleven authored-kind pages gain the generated `icon` field
  row, and thirteen pages carry the kind's icon.
- `docs/contracts/channel-adapter.md`: `entries[].icon` now applies to a
  `coordinator` entry. The built-in set's names and the kind-default table
  live in `docs/concepts.md`.
- `docs/console.md`: "a pipeline wears the icon it declares" becomes every
  entity, and the fallback row changes from the class glyph to the kind
  default.
- `docs/configuration.md`: the new `icon` values, per chart.
- `docs/integrations/*.md`: a bundle page that shows a rendered object.
- `docs/security.md`: the browser fetch for a `<set>:<name>` reference now
  reaches ten more fields.
- `docs/CHANGELOG.md`: the new field and the changed fallback.
- `.claude/rules/adapters.md`, `.claude/rules/terminology.md`: an adapter CR's
  metadata now includes `icon`, and the kind table names each default.
- `docs/CLAUDE.md`: the `{: .ao-icon-*}` row covers every kind.

**Adopter site made untrue**

- `docs/index.md`: the landing page's kind cards use the new set.
- `docs/introduction.md`: the domain model names each kind with its icon.
- `docs/getting-started.md`: the route a reader writes may declare an `icon`.
- `docs/console-guide.md`: what a viewer sees beside a name.
- `docs/guides/*`: generated `yaml` blocks for chart objects gain `icon`.
- `docs/installation.md`: unaffected, stated so it is checked rather than
  assumed.
- `README.md`: the kind list, if the landing page's cards change shape.
- Screenshots and the demo recording: every console view changes.
