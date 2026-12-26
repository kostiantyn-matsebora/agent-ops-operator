## ADDED Requirements

### Requirement: The consolidation judges a manager file against its module and layer

For every changed file under the manager, the consolidation SHALL be told the module and the layer the file belongs to, read from the manager's table of modules and layers.

It SHALL raise a finding where a changed file does work that belongs to another layer, even though no import rule is broken. Such findings are:

- a trigger that holds a rule
- a handler that holds a rule of its own
- a contract type that carries a live object

A per-file reading sees one file and cannot judge this, so the judgement SHALL be made in the consolidation, across files.

The consolidation SHALL NOT raise a finding the import check already reports as a failed check. That failure is a work item of its own.

#### Scenario: A rule is written inside a trigger

- **WHEN** a changed route handler decides something the module's domain package should decide
- **THEN** the consolidation raises one finding that names the file, the layer it is in and the layer the logic belongs to

#### Scenario: A handler holds a rule of its own

- **WHEN** a changed handler contains a decision that no domain function of its module expresses
- **THEN** the consolidation raises one finding that names the handler and the domain package the rule belongs in

#### Scenario: A contract type carries a live object

- **WHEN** a changed contract type has a field holding a client, a store or another live object
- **THEN** the consolidation raises one finding that names the type and asks for plain data

#### Scenario: The import check already failed on it

- **WHEN** a changed file breaks an import rule and the import check has failed
- **THEN** the consolidation posts no finding for that import

#### Scenario: A file outside the manager

- **WHEN** a changed file is not under the manager
- **THEN** no module or layer is attached to it and this judgement is not made
