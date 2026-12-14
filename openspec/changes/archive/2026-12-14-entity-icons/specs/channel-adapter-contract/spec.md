## ADDED Requirements

### Requirement: A coordinator vocabulary entry carries the declared icon

A vocabulary entry of kind `coordinator` SHALL carry `entries[].icon` as the Coordinator declares it, as an entry of kind `pipeline` already does. The manager SHALL publish the string as declared and SHALL publish no icon when none is declared. It SHALL NOT publish a kind default.

An adapter SHALL draw what its transport can and omit the rest. An adapter MAY draw the kind default for an entry that declares none. It SHALL NOT be required to.

The vocabulary revision SHALL change when a Coordinator's icon changes.

```json
{ "kind": "coordinator", "name": "triage", "icon": "aops:search" }
```

#### Scenario: A declared Coordinator icon is published
- **WHEN** a Ready Coordinator declares `aops:search`
- **THEN** its vocabulary entry carries `"icon": "aops:search"`

#### Scenario: No icon declared publishes none
- **WHEN** a Ready Coordinator declares no icon
- **THEN** its entry carries no `icon` and no kind default

#### Scenario: A changed icon changes the revision
- **WHEN** a Coordinator's icon changes
- **THEN** the vocabulary revision differs from the one before

#### Scenario: An adapter owes no icon
- **WHEN** an adapter's transport cannot draw an entry's icon
- **THEN** the adapter omits it and remains conformant
