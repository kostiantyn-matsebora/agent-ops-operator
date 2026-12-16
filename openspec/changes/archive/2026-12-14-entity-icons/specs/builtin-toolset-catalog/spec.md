## MODIFIED Requirements

### Requirement: The chart ships built-in tools as risk-split toolsets

The chart SHALL render `MCPToolset` CRs covering the runtime's built-in
tools, split by risk rather than as one list:

| Risk | Tools |
|---|---|
| observation | `Read`, `Grep`, `Glob` |
| execution | `Bash` |
| workspace mutation | `Edit`, `Write` |
| outbound web search | `WebSearch` |

Each toolset wears its own icon, one per default name:

| Toolset | Icon |
|---|---|
| `agentops-observe` (observation) | `aops:agentops-observe` |
| `agentops-shell` (execution) | `aops:terminal` |
| `agentops-edit` (workspace mutation) | `aops:agentops-edit` |
| `agentops-websearch` (outbound web search) | `aops:search` |

`agentops-coordinate` is not a risk class and this requirement does not render it. The chart's coordinator and reaper templates bind it, and it wears `aops:tools`.

Default names SHALL be values-overridable and each tool list
values-extendable. Adding a built-in the runtime gains then needs no new CR
kind and no chart change. Rendering SHALL be gated on a values flag
defaulting to on.

The patterns are opaque strings handed to the runtime. `MCPToolset`'s
wiring still resolves to nothing beyond the objects themselves, so
shipping one adds no RBAC and no wiring of its own.

`MCPToolset` now carries a status subresource and a reconciler, both added
by `entity-icons` design D-11. Their one purpose is fetching and tracking
`spec.icon`, the same way every other icon-bearing kind does.

The status SHALL hold no field about the toolset's own wiring, only the
icon-fetch outcome. Toolsets are referencable from `Pipeline.spec.toolsets`
only — AgentProfiles declare no capabilities.

These names are RUNTIME-INTERPRETED. The manager passes tool patterns
through opaquely and holds no definition of what `Read` or `Bash` does.
Each runtime image decides what it can provide.

More than one runtime may therefore implement this vocabulary, and each
SHALL provide what it can and REPORT what it cannot. Naming an
unimplemented tool in the run matters — dropping it silently or
substituting another does not.

Silence would make a Pipeline look correctly wired while its agent cannot
do what the binding granted. A binding is therefore never rejected for
naming a tool some runtime lacks.

Which tools exist is a property of the runtime executing the
conversation, and it is knowable only there.

Web search is outbound network egress rather than local filesystem or
shell access. That is why it is its own category rather than folded into
observation.

A route trusted to read the workspace is not thereby trusted to reach the
open internet. The two SHALL remain independently bindable.

#### Scenario: A fresh install exposes the vocabulary

- **WHEN** the chart is installed with defaults
- **THEN** the observation, execution, mutation and web-search toolsets exist
  and are referencable from any Pipeline's `toolsets` binding

#### Scenario: The catalog is extendable without a chart change

- **WHEN** an operator adds a tool name to the observation toolset's values list
- **THEN** the rendered `MCPToolset` grants it, and every binding referencing
  that toolset picks it up at the next work unit

#### Scenario: The catalog can be omitted entirely

- **WHEN** the built-in toolsets values flag is disabled
- **THEN** no toolset objects render, and any Pipeline whose bindings referenced
  them reports `Ready=False` naming the missing refs

#### Scenario: Two runtimes serve one binding

- **WHEN** two Pipelines bind the same built-in toolset but route to profiles on
  different runtime images
- **THEN** each conversation gets the tools its own runtime implements, and the
  binding is unchanged

#### Scenario: A runtime lacks a granted tool

- **WHEN** a conversation runs on a runtime that does not implement a tool its
  allowlist carries
- **THEN** the run states that the tool is unavailable on that runtime
- **AND** neither the manager nor the Pipeline reports an error, because the
  binding is correct and the gap is the runtime's

#### Scenario: An MCPToolset's icon fetch failure never touches its wiring

- **WHEN** an `MCPToolset`'s `spec.icon` names a reference the manager fails to
  fetch
- **THEN** the toolset's status gains an icon-fetch condition naming the
  failure
- **AND** every Pipeline referencing it keeps resolving its tool patterns
  exactly as before
