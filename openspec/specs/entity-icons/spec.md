# entity-icons Specification

## Purpose
Every kind an adopter sees has one icon rule. A reference grammar states an icon. A closed built-in set names the icons every surface carries.

Each kind has a default and an object may declare its own. This capability owns the grammar, the set, the defaults, the field and the inheritance.

## Requirements

### Requirement: An icon is one reference grammar

An icon SHALL be stated as a reference string in exactly one of four forms, for a kind and for an object alike.

| Form | Example | Drawn from |
|---|---|---|
| `aops:<name>` | `aops:kubernetes` | the built-in set, shipped inside each drawing surface |
| `<set>:<name>` | `mdi:kubernetes` | a public icon set, fetched and stored once by the manager, then served from that stored copy |
| an `http` or `https` URL | `https://example.org/logo.svg` | the URL, fetched and stored once by the manager, then served from that stored copy |
| an emoji or text | `🔎` | the string itself |

A reference SHALL NOT exceed 256 characters. A reference of the first form SHALL need no network access.

A browser or text surface SHALL NOT reach a third party for the second or third form. See "A non-`aops:` icon is fetched once, by the manager, never by a browser" below.

#### Scenario: Each form is a valid reference
- **WHEN** an object declares `aops:kubernetes`, `mdi:kubernetes`, an `https` URL or an emoji as its icon
- **THEN** every one is accepted

#### Scenario: A reference over the bound is refused
- **WHEN** an object declares an icon of 257 characters
- **THEN** admission refuses it, naming the length bound

### Requirement: The built-in set is a closed named list

The built-in `aops:` set SHALL be the closed list below. Every drawing surface that draws `aops:` references SHALL carry every name in it.

| Group | Names |
|---|---|
| Kind defaults | `pipeline`, `coordinator`, `agent-capability`, `agent-profile`, `agent-runtime`, `channel`, `channel-adapter`, `signal-source`, `signal-adapter`, `signal`, `conversation`, `mcp-toolset`, `mcp-config` |
| Existing | `kubernetes`, `observe`, `operate`, `alert`, `home`, `chat`, `user`, `agent`, `system`, `workload` |
| Generic, for chart objects | `schedule`, `webhook`, `events`, `send`, `pulse`, `search`, `terminal`, `tools` |
| Chart object identities | one per shipped object, listed below |
| Product marks | `k8s-mark`, `home-assistant-mark`, `prometheus-mark`, `alertmanager-mark`, `pulse-mark`, `telegram-mark`, `claude-mark`, `pi-mark`, `ollama-mark`, `copilot-mark`, `agent-ops-mark` |

The fourth group's names, one per shipped object, none reused:

```
agentops-edit, agentops-observe, alert-investigate, alert-investigator-profile,
alert-source, alertmanager, claude-cli-runtime, claude-runtime,
cluster-events, console-adapter, console-channel, console-signal,
console-source, coordinate-config, coordinator-profile, coordinator-root,
copilot-runtime, default-runtime, ha-actions, ha-admin-api, ha-admin-toolset,
ha-api, ha-control, ha-logs, ha-observability, ha-operator, ha-ops, ha-user,
home-assistant-signal, k8s-admin-toolset, k8s-api, k8s-engineer, k8s-events,
k8s-observability, k8s-observe, k8s-operate, k8s-observe-pipeline,
ollama-runtime, pi-runtime, prometheus-api,
prometheus-observability, pulse-admin-toolset, pulse-observability,
pulse-observer-capability, pulse-observer-mcp, pulse-observer-profile,
pulse-operator-capability, pulse-operator-mcp, pulse-operator-profile,
pulse-signal, pulse-alerts, reaper-capability, reaper-cron, reaper-profile,
reaper-sweep, telegram-adapter, telegram-channel, telegram-signal,
telegram-source
```

Three built-in toolsets have no identity of their own in the list above. Each wears one generic-group name that nothing else uses:

| Toolset | Icon |
|---|---|
| `agentops-shell` | `aops:terminal` |
| `agentops-websearch` | `aops:search` |
| `agentops-coordinate` | `aops:tools` |

**The list is drafted, never closed against growth.** A new chart-rendered object earns a new name in the fourth and fifth groups the moment it exists.

- **The first three groups** are what a hand-authored object may choose from.
- **The fourth group** is what the chart itself has already claimed. One name per object, none reused.
- **The fifth group, product marks,** is chart-only too — a base silhouette with no object of its own, composed under a fourth-group name's badge. A hand-authored object never declares one directly.
- **Each fourth-group drawing is a product mark plus a role badge**, the badge in the lower-right 8x8. A reader sees the product first, the role second. See `design.md` D-8's second supersession.
- **`alertmanager` carries no role suffix**, unlike its bundle's other `alert-*` names. It is the SignalAdapter CR's own routing-key name (`adapters.md`), not a free display choice, and the chart's shipped `name:` default is itself the bare word `alertmanager` — a suffixed icon identity would name something the object itself does not.
- **The vendor names in both chart groups are intentional product identifiers**, naming the real external system each shipped object faces (`kubernetes`, `home-assistant`, `prometheus`, `alertmanager`, `pulse`, `telegram`, `claude`, `ollama`, `copilot`, `pi`), not an accidental leak of vendor detail into the contract.

A surface that draws text only, such as a chat command menu, SHALL map each name to an emoji. A name SHALL be added to this contract and to every surface in the same change.

#### Scenario: A surface carries the whole set
- **WHEN** a surface draws `aops:` references
- **THEN** it draws every name in the list and none is missing

#### Scenario: A text-only surface maps each name
- **WHEN** a chat menu shows an entry declaring `aops:schedule`
- **THEN** it shows the emoji it maps that name to

#### Scenario: A new name travels with every surface
- **WHEN** a change adds a name to the set
- **THEN** the same change adds it to the contract and to every surface

### Requirement: Thirteen kinds have a default icon

Each kind below SHALL have the default icon shown. The default is part of this contract and is never a surface's own choice. Each default SHALL be a distinct built-in name.

| Kind | Default icon |
|---|---|
| `Pipeline` | `aops:pipeline` |
| `Coordinator` | `aops:coordinator` |
| `AgentCapability` | `aops:agent-capability` |
| `AgentProfile` | `aops:agent-profile` |
| `AgentRuntime` | `aops:agent-runtime` |
| `Channel` | `aops:channel` |
| `ChannelAdapter` | `aops:channel-adapter` |
| `SignalSource` | `aops:signal-source` |
| `SignalAdapter` | `aops:signal-adapter` |
| `Signal` | `aops:signal` |
| `Conversation` | `aops:conversation` |
| `MCPToolset` | `aops:mcp-toolset` |
| `MCPConfig` | `aops:mcp-config` |

`ConversationInput` and `ControlPlaneProbe` SHALL have no default, because no surface shows them.

#### Scenario: No two kinds share a default
- **WHEN** the thirteen defaults are compared
- **THEN** no two are the same name

#### Scenario: Every default is in the built-in set
- **WHEN** a default is looked up in the built-in set
- **THEN** it is found

### Requirement: Eleven authored kinds declare an optional icon

`spec.icon` SHALL be an optional field on `Pipeline`, `Coordinator`, `AgentCapability`, `AgentProfile`, `AgentRuntime`, `Channel`, `ChannelAdapter`, `SignalSource`, `SignalAdapter`, `MCPToolset` and `MCPConfig`. It SHALL take the grammar and the length bound above on every kind.

```yaml
apiVersion: agentops.dev/v1alpha1
kind: Coordinator
metadata:
  name: triage
spec:
  icon: aops:search
```

An object that declares no icon SHALL wear its kind's default.

#### Scenario: A manifest with no icon is unchanged
- **WHEN** an existing manifest without `icon` is applied
- **THEN** it is accepted and its object wears its kind's default

#### Scenario: Ten kinds gain the field
- **WHEN** a `Coordinator` is applied with `spec.icon`
- **THEN** it is accepted, as a `Pipeline` already is

### Requirement: An icon is interface metadata and never wiring

`spec.icon` SHALL be interface metadata. Nothing SHALL route on it and no condition SHALL read it. `Ready`, `Wired` and `Served` SHALL be unaffected by its presence, absence or value. Removing it SHALL change where no signal goes.

It SHALL NOT be snapshotted onto a `Conversation`. A surface SHALL look it up live. On a `ChannelAdapter` or `SignalAdapter` it SHALL be the same category as `configSchema`. Adapter CRs otherwise carry no configuration.

#### Scenario: Conditions ignore the icon
- **WHEN** a `Channel` gains, changes or loses `spec.icon`
- **THEN** its `Ready`, `Wired` and `Served` conditions are unchanged

#### Scenario: Routing ignores the icon
- **WHEN** a `Pipeline` icon is removed
- **THEN** every signal and chat command routes exactly as before

#### Scenario: An inflight conversation is not re-snapshotted
- **WHEN** a Pipeline's icon changes while a conversation it originated is open
- **THEN** a surface draws the new icon and the conversation record is unchanged

### Requirement: A Conversation and a Signal inherit an icon

A `Conversation` and a `Signal` SHALL declare no icon. A Conversation SHALL wear the resolved icon of the Pipeline or Coordinator that originated it, named by its provenance. A Signal SHALL wear the resolved icon of its `SignalSource`.

When the originator is gone or unknown, each SHALL wear its own kind's default.

#### Scenario: A conversation wears its Pipeline's icon
- **WHEN** a conversation was originated by a Pipeline declaring `aops:search`
- **THEN** a surface draws `aops:search` for the conversation

#### Scenario: A signal wears its source's icon
- **WHEN** a signal came from a SignalSource declaring no icon
- **THEN** a surface draws the `SignalSource` default for the signal

#### Scenario: A deleted originator falls back
- **WHEN** the originating Pipeline no longer exists
- **THEN** a surface draws `aops:conversation` for the conversation

### Requirement: A surface resolves an icon by one order

A drawing surface SHALL resolve an object's icon in this order:

1. The declared reference, if the surface can draw it.
2. The kind's default.

An absent, empty, unknown-name or undrawable reference SHALL fall back to the kind default. Nothing SHALL fail over an icon. No condition, no error and no admission refusal beyond the length bound SHALL result.

#### Scenario: An unknown built-in name falls back
- **WHEN** an object declares `aops:no-such-name`
- **THEN** the surface draws the kind default and reports no error

#### Scenario: An undrawable form falls back
- **WHEN** a text-only surface meets an object declaring an `https` URL
- **THEN** it draws the kind default or omits the icon, and nothing fails

#### Scenario: An empty string falls back
- **WHEN** an object declares an empty icon
- **THEN** the surface draws the kind default

### Requirement: The manager publishes the declared string and nothing else

The manager SHALL publish the declared icon string verbatim and SHALL interpret it no further. It SHALL NOT substitute the kind default. Resolving the default SHALL be each drawing surface's job.

#### Scenario: A declared icon is published as written
- **WHEN** an object declares `mdi:kubernetes`
- **THEN** the manager publishes exactly `mdi:kubernetes`

#### Scenario: An absent icon publishes nothing
- **WHEN** an object declares no icon
- **THEN** the manager publishes no icon for it and does not publish its kind default

### Requirement: Every chart-rendered authored object declares an icon, its own

Every object of an authored kind that a shipped chart renders SHALL declare `spec.icon`.

The reference SHALL be an `aops:` reference, never a fetched set or a URL. An air-gapped install then draws everything. It SHALL be settable through a chart value that has a shipped default.

**The shipped default SHALL be unique to that object across the whole install.** No two chart-rendered objects SHALL share a default, whatever kinds they are.

**A chart-rendered object's default SHALL NOT be its kind's default.** The kind default exists only for a user-created object that leaves `icon` unset.

#### Scenario: A rendered object carries an icon
- **WHEN** a shipped chart renders a `SignalSource`
- **THEN** the object declares an `aops:` icon

#### Scenario: A value overrides the default
- **WHEN** an adopter sets the chart's icon value for an object
- **THEN** the rendered object declares that value

#### Scenario: A render without an icon is refused
- **WHEN** a chart template renders an authored object with no `spec.icon`
- **THEN** the chart's render test fails

#### Scenario: A chart object on its kind default is refused
- **WHEN** every bundle renders with no icon override
- **THEN** no rendered object's icon equals its own kind's default

#### Scenario: Two chart objects sharing an icon are refused
- **WHEN** every bundle renders with no icon override
- **THEN** no two rendered objects declare the same `spec.icon`

### Requirement: A non-`aops:` icon is fetched once, by the manager, never by a browser

A reference of the `<set>:<name>` or `http(s)` form SHALL be fetched by the
manager, keyed by the reference string, and stored before it is served to
any surface. A drawing surface SHALL NOT fetch either form directly.

The manager SHALL fetch a reference only when its library — the built-in
set plus every reference already stored — does not already hold it. Two
objects naming the same reference SHALL cost one fetch.

The fetch request SHALL send an `Accept` header naming only
`image/svg+xml`, `image/png`, `image/webp`, `image/jpeg` and `image/gif`.
A response SHALL be accepted only when its `Content-Type` is one of those
five, whatever the reference's own extension claimed.

A response over 256 KiB, slower than 5 seconds, or whose resolved
address is private, loopback or link-local on any redirect hop, SHALL be
refused.

An SVG response SHALL be sanitized before storage: no `<script>` element
and no reference leaving the document (`xlink:href`, `<image>`, a CSS
`url()`).

#### Scenario: A reused reference costs one fetch
- **WHEN** ten objects each declare `mdi:kubernetes`, none yet in the library
- **THEN** the manager fetches it once and all ten objects' icon serves from that one stored copy

#### Scenario: A non-image response is refused
- **WHEN** the fetch's response carries `Content-Type: text/html`
- **THEN** the manager refuses it, whatever the URL's extension claimed

#### Scenario: A private address is refused
- **WHEN** a declared URL resolves to a loopback, private or link-local address, on the initial request or a redirect
- **THEN** the manager refuses the fetch

#### Scenario: An oversized or slow response is refused
- **WHEN** a response exceeds 256 KiB or the fetch exceeds 5 seconds
- **THEN** the manager refuses it and stores nothing

### Requirement: A failed fetch keeps the last good copy and never blocks reconcile

When a fetch fails and the library already holds a prior copy for that
reference, the stored copy SHALL be kept and served unchanged. When the
library holds none, a surface SHALL draw the kind default.

Either way, the object naming the reference SHALL gain a condition stating
the failure. The object's reconcile SHALL NOT be refused or delayed over
an icon fetch.

An object that moves its icon back onto a built-in reference, or clears it,
SHALL lose a condition a prior failure left — the condition names the
reference that failed, and that reference is no longer the one in force.

#### Scenario: A failed re-fetch keeps serving the old icon
- **WHEN** an object's icon is updated to a reference the fetch then fails to reach, and the library already held a prior copy under that reference
- **THEN** every surface keeps drawing the prior stored copy and the object gains a condition naming the failure

#### Scenario: A first-ever fetch failure falls back to the kind default
- **WHEN** an object declares a reference the library has never held, and the fetch fails
- **THEN** a surface draws the object's kind default and the object gains a condition naming the failure

#### Scenario: Reconcile proceeds regardless
- **WHEN** an icon fetch is pending, failed or refused
- **THEN** the object's other conditions and reconcile outcome are unaffected

#### Scenario: A return to a built-in reference clears the stale condition
- **WHEN** an object carrying a failure condition for a prior reference is edited to name a built-in `aops:` reference, or to clear the field
- **THEN** the condition a prior failure left is removed, and no new one is set in its place

### Requirement: The manager serves a stored icon by its reference and never fetches on a read

The manager SHALL serve a stored icon at `GET /state/icons?ref=<reference>`, behind the same authorization as its other `/state/*` reads. The reference is a query parameter because a URL reference carries its own `//`.

The response SHALL carry the stored copy's content type and bytes. A reference the manager holds no copy of SHALL answer `404`, and a read SHALL NOT start a fetch. The only parameter accepted is `ref`.

A built-in `aops:` reference SHALL NOT be served here. A surface draws it from its own bundled set.

A browser or any other surface SHALL reach a non-built-in icon through this read alone, and SHALL NOT fetch a third party itself.

#### Scenario: A stored icon is read
- **WHEN** a caller with `/state/*` access reads `GET /state/icons?ref=mdi:kubernetes` and the manager holds that reference
- **THEN** the answer is `200` with the stored content type and the stored bytes

#### Scenario: An unknown reference is read
- **WHEN** a caller reads a reference the manager never fetched, or fetched and failed with no earlier good copy
- **THEN** the answer is `404` and no fetch is started

#### Scenario: An unknown parameter is sent
- **WHEN** a caller adds any parameter besides `ref`
- **THEN** the request is refused
