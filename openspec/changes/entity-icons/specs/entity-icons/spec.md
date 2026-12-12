## Purpose

Every kind an adopter sees has one icon rule. A reference grammar states an icon. A closed built-in set names the icons every surface carries.

Each kind has a default and an object may declare its own. This capability owns the grammar, the set, the defaults, the field and the inheritance.

## ADDED Requirements

### Requirement: An icon is one reference grammar

An icon SHALL be stated as a reference string in exactly one of four forms, for a kind and for an object alike.

| Form | Example | Drawn from |
|---|---|---|
| `aops:<name>` | `aops:kubernetes` | the built-in set, shipped inside each drawing surface |
| `<set>:<name>` | `mdi:kubernetes` | a public icon set, fetched by the surface |
| an `http` or `https` URL | `https://example.org/logo.svg` | the URL, fetched by the surface |
| an emoji or text | `🔎` | the string itself |

A reference SHALL NOT exceed 256 characters. A reference of the first form SHALL need no network access.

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
| Chart object identities | `agentops-edit`, `agentops-observe`, `alert-investigate`, `alert-investigator-profile`, `alert-source`, `alertmanager`, `claude-runtime`, `cluster-events`, `console-adapter`, `console-channel`, `console-signal`, `console-source`, `coordinate-config`, `coordinator-profile`, `coordinator-root`, `default-runtime`, `ha-actions`, `ha-admin-api`, `ha-admin-toolset`, `ha-api`, `ha-control`, `ha-logs`, `ha-observability`, `ha-operator`, `ha-ops`, `ha-user`, `home-assistant-signal`, `k8s-admin-toolset`, `k8s-api`, `k8s-engineer`, `k8s-events`, `k8s-observability`, `k8s-observe`, `k8s-operate`, `pi-runtime`, `prometheus-api`, `prometheus-observability`, `pulse-admin-toolset`, `pulse-observability`, `pulse-observer-capability`, `pulse-observer-mcp`, `pulse-observer-profile`, `pulse-operator-capability`, `pulse-operator-mcp`, `pulse-operator-profile`, `pulse-signal`, `pulse-alerts`, `reaper-capability`, `reaper-cron`, `reaper-profile`, `reaper-sweep`, `telegram-adapter`, `telegram-channel`, `telegram-signal`, `telegram-source`, `k8s-observe-pipeline` |

**The list is drafted, never closed against growth.** A new chart-rendered object earns a new name in the fourth group the moment it exists.

- **The first three groups** are what a hand-authored object may choose from.
- **The fourth group** is what the chart itself has already claimed. One name per object, none reused.
- **Each fourth-group drawing is a domain base plus a role badge**, in the lower-right 8x8. A family sharing a lane stays visually related. Every member still stays distinct. See `design.md` D-8.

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
