# console-entity-icons Specification

## Purpose
Where the console draws a domain entity's icon, how it resolves one, and the
guarantee that every surface, both looks and the topology graph draw the same
icon for the same object.

## Requirements

### Requirement: Every mention of an entity wears its icon

The console SHALL draw an icon wherever it names an entity of a kind the
`entity-icons` capability gives a default to.

- Naming an OBJECT, it SHALL draw that object's resolved icon beside the name.
- Naming a KIND, it SHALL draw the kind's default icon beside the kind's title.

The surfaces are at least these, in both looks:

| Surface | Names |
|---|---|
| Navigation | each kind under Configuration |
| Configuration index | each kind |
| Configuration kind table | the kind in the heading, each object row, each reference cell |
| Configuration detail | the object in the heading, the crumb, each reference chip |
| Conversation list | each conversation's originating Pipeline or Coordinator |
| Thread and its secondary views | the conversation, its Pipeline or Coordinator, profile, runtime, bound channels and source |
| Signal cards and the Signals list | the signal and its source |
| Signal routing | each source, adapter and claiming Pipeline or Coordinator |
| Overview | each kind in the rollup, each object a finding names |
| Queues | each conversation and its Pipeline or Coordinator |
| New conversation | each Pipeline and Coordinator offered |
| Vocabulary | each Pipeline and Coordinator entry |
| Topology | each node of a CRD kind, each Components/Infrastructure node naming exactly one domain object, the panel, the class filters and the legend |

A surface added later that names an entity SHALL draw its icon by the same
rule.

#### Scenario: A reference chip names a channel

- **WHEN** a viewer opens a Pipeline's Configuration detail and the Pipeline
  lists a Channel that declares `icon: aops:send`
- **THEN** the Channel's reference chip shows the `aops:send` icon beside the
  Channel's name

#### Scenario: A kind is named without an object

- **WHEN** a viewer opens the Configuration index
- **THEN** each of the thirteen kinds shows its default icon beside its title
- **AND** no two kinds show the same icon

#### Scenario: An object declares nothing

- **WHEN** a SignalSource with no `spec.icon` appears in Signal routing
- **THEN** it shows the SignalSource kind's default icon

### Requirement: One resolution serves every surface

The console SHALL resolve an entity's icon in one place, shared by both looks
and by the topology graph. The same object SHALL show the same icon on every
surface at the same moment.

Resolution SHALL follow the `entity-icons` order: the declared reference when
it can be drawn, otherwise the kind's default.

| Declared reference | Drawn |
|---|---|
| a built-in name the set holds | that built-in drawing |
| a URL or a named public set that loads | that image |
| an emoji or other text | that text |
| nothing, an unknown built-in name, or an image that fails to load | the kind's default |

A Conversation SHALL show the resolved icon of the Pipeline or Coordinator
that originated it. A Signal SHALL show its SignalSource's. Either SHALL show
its own kind's default when the originator no longer exists.

#### Scenario: The two looks agree

- **WHEN** the same install is viewed in the classic look and in the
  workspace look
- **THEN** every object shows the same icon in both

#### Scenario: A fetched icon fails to load

- **WHEN** an AgentProfile declares `icon: mdi:no-such-name` and the
  manager has no stored copy for that reference
- **THEN** the profile shows the AgentProfile kind's default icon
- **AND** no broken-image mark and no error is shown

#### Scenario: A conversation outlives its Pipeline

- **WHEN** a conversation's originating Pipeline has been deleted
- **THEN** the conversation shows the Conversation kind's default icon

#### Scenario: An icon is changed on a live object

- **WHEN** an adopter changes a Coordinator's `spec.icon`
- **THEN** every open surface naming that Coordinator, and every conversation
  it originated, shows the new icon without a reload

### Requirement: The topology graph draws entity icons, not a second glyph set

A topology node of a CRD kind SHALL draw the object's resolved icon inside its
mark, by the same resolution as every other surface. The console SHALL NOT
keep a separate per-kind glyph for a CRD kind.

A node's outline SHALL stay what tells classes apart at a distance, and the
icon SHALL stay inside the outline's clear area.

A component or infrastructure node that names exactly one domain object SHALL
wear that object's resolved icon, by the same resolution a CRD-kind node uses.

A node that names none or several is not a domain entity. It SHALL keep its
own glyph.

#### Scenario: A node declares nothing

- **WHEN** the Model view draws a Channel with no `spec.icon`
- **THEN** the node's mark holds the Channel kind's default icon, the one the
  Configuration index shows for Channels

#### Scenario: A node declares its own

- **WHEN** the Model view draws an MCPToolset declaring `icon: aops:terminal`
- **THEN** the node's mark holds the `aops:terminal` icon inside its outline

#### Scenario: A pod runs one named domain object

- **WHEN** the Infrastructure view draws a pod whose component implements
  exactly one SignalAdapter
- **THEN** it draws that SignalAdapter's resolved icon, not the pod's own
  glyph

#### Scenario: A pod runs no single domain object

- **WHEN** the Infrastructure view draws the manager's own pod
- **THEN** it draws the pod's own glyph, unchanged

### Requirement: An icon never carries meaning alone

An icon beside a name SHALL be decorative to assistive technology. Where a
collapsed surface shows an icon with no visible name, the icon SHALL carry the
name as its accessible label.

An icon SHALL NOT be the only thing that distinguishes two entities, and SHALL
NOT convey state. Health and severity keep their own marks.

A built-in icon SHALL be drawn in the current text colour, so it follows the
theme with no per-theme variant.

#### Scenario: A screen reader reads a row

- **WHEN** a screen reader reads a Configuration row
- **THEN** it announces the object's name once, and announces nothing for the
  icon

#### Scenario: The navigation is collapsed

- **WHEN** the navigation is collapsed to icons
- **THEN** each kind's icon carries the kind's title as its accessible label

### Requirement: No browser ever reaches a third party for an icon

The console SHALL draw every built-in icon from its own bundle.

A browser SHALL NOT fetch a named public set or a URL icon directly.
Either form SHALL draw from the manager's own origin, which serves a copy
it already fetched and stored (`entity-icons`'s manager-side fetch
requirement).

An install whose browsers reach no third party SHALL draw every kind
default and every chart-shipped object's icon, since the chart declares
`aops:` references only.

The manager MAY redirect or disable the icon-service host it fetches a
named set from.

Disabled, an object naming one SHALL show its kind's default, same as an
object naming a reference the manager could not reach at all.

#### Scenario: An air-gapped install

- **WHEN** the console is opened with only chart-shipped objects installed
  and the manager's icon-service host unset
- **THEN** every object shows an icon and the browser requests nothing
  outside the console's own origin

#### Scenario: A public set with the manager's fetch disabled

- **WHEN** an object declares `icon: mdi:kubernetes` and the manager's
  icon-service host is disabled
- **THEN** the object shows its kind's default icon

#### Scenario: A browser never dials a third party, even for a declared URL

- **WHEN** an object declares `icon: https://example.org/logo.svg`
- **THEN** the browser's request for that icon goes to the manager's own
  origin, never to `example.org`
