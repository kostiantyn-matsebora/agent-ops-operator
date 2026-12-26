# manager-module-boundaries Specification

## Purpose

The structure of the manager: its modules, the layer of each package, what may import what, how one module reaches another, and who owns which state.

It exists so a part of the manager can move into its own service without editing the rest. A program, not a reviewer, refuses a change that breaks the structure.

## Requirements

### Requirement: Every package of the manager belongs to one layer of one module, to the foundation, or to the kernel

Every Go package under the manager SHALL be listed in one machine-readable table that names its module and its layer, or names it as the foundation or the kernel.

The layers SHALL be trigger, handler, store, domain and foundation, ranked downward in that order. A module's contract package sits at the domain's rank.

A module's composition (`module.go`) and main (`cmd/manager`) sit above the trigger. A package SHALL import only packages of its own layer or a lower one.

The kernel SHALL be one package outside the layers, holding identifiers, namespaces and the error vocabulary. Any package MAY import it, and it SHALL import only the standard library and the foundation.

A store package SHALL hold its module's state records and the mappers between a record and a domain value or a CRD type.

It SHALL import the state contract (`internal/foundation/state`, which is part of the foundation), the module's domain and contract packages and the CRD types. It SHALL hold no handler or domain rule.

A domain package SHALL import no HTTP package, no Kubernetes client, no bus transport and no CRD type.

#### Scenario: A package listed nowhere

- **WHEN** a package exists under the manager and the table does not list it
- **THEN** the import check fails and names the package

#### Scenario: A lower layer imports a higher one

- **WHEN** a domain package imports a handler or a trigger package
- **THEN** the import check fails and names the file, the line and the rule

#### Scenario: A domain package imports a transport

- **WHEN** a domain package imports an HTTP, Kubernetes client or bus transport package
- **THEN** the import check fails

### Requirement: A module is reached only through its contract

Each module SHALL expose one contract package holding its commands, its queries, their results and plain data types. Another module SHALL import that package and no other package of the module.

A contract type SHALL be plain data that can cross a process boundary unchanged. It SHALL carry no CRD type, no stored record type and no reference to a live object.

#### Scenario: A module imports another module's implementation

- **WHEN** a package of one module imports a handler, domain, store or trigger package of another
- **THEN** the import check fails and names both modules

#### Scenario: A contract type is serialised

- **WHEN** any command, query or result type of any contract is encoded and decoded
- **THEN** the decoded value equals the original

### Requirement: Modules talk only through the command processor and the query processor

A module that needs another module to change state SHALL send a command from that module's contract. A module that needs another module's data SHALL execute a query from that module's contract. A module SHALL make no direct call into another module.

The caller SHALL NOT be able to tell whether the handler runs in its own process.

#### Scenario: A handler needs another module's data

- **WHEN** a handler of one module needs a record another module owns
- **THEN** it executes that module's query and receives plain data

#### Scenario: An async command's target is delivered by the bus

- **WHEN** an async command's routing is changed from in-process delivery to the bus
- **THEN** no caller of that command changes

### Requirement: A module owns its state, and shared state is foundation-owned

Each collection of the state store SHALL have one owning module, or SHALL be foundation-shared. The foundation holds the schema of a shared collection.

The shared collections are the conversation, run and blob records and the adapter-state collection. The modules that use one own their own logic over it.

The owner SHALL read and write it directly. Every other module SHALL read a module-owned collection through a query and change it through a command.

A module SHALL be given its own collections and no others when it is composed. A foundation-shared collection SHALL be reached through the foundation state store, never handed to a module as its own.

Readers outside the manager SHALL keep reading through `/state/*`, unchanged.

#### Scenario: A module reaches another module's collection

- **WHEN** code in one module names a collection another module owns
- **THEN** it does not compile, because the module was never given that collection

#### Scenario: A shared mechanism collection

- **WHEN** a channel adapter and a signal adapter both write `AdapterState`
- **THEN** each reaches it through the foundation state store that owns it, and neither imports the other

#### Scenario: The shared conversation record

- **WHEN** channels, coordination, runtimes and conversations all read or write the conversation record
- **THEN** each reaches it through the foundation state store that holds its schema, and the conversations module owns the conversation logic over it, not the collection exclusively

#### Scenario: An outside reader

- **WHEN** the console or housekeeping lists conversations
- **THEN** it reads `/state/conversations` and receives what it received before this change

### Requirement: A module can be composed alone

Each module SHALL expose one composition entry that registers its handlers and returns its triggers. The manager's binary SHALL be a composition of every module's entry.

A module composed alone, with the processors and its own state, SHALL start. A command or query addressed to a module that is absent SHALL be refused with an error from the closed vocabulary.

#### Scenario: One module starts by itself

- **WHEN** a single module is composed with an in-memory bus and its own state, and no other module
- **THEN** it starts and serves its own commands and queries

#### Scenario: The target module is absent

- **WHEN** a handler sends a command to a module that was not composed
- **THEN** the caller receives a refusal with an error code, and the process does not panic

### Requirement: A reconciler belongs to the module that owns its kind

The reconcile loop of a kind SHALL be a trigger of the module that owns the kind. It SHALL send that module's command and map the result to a requeue. A non-leader SHALL send no command from a reconcile loop.

#### Scenario: A kind changes

- **WHEN** an object of a kind changes on the leader
- **THEN** the owning module's reconcile command runs and the object ends in the state it ended in before this change

#### Scenario: A replica that is not the leader

- **WHEN** a replica is not the leader
- **THEN** its reconcile loops send no command

### Requirement: Functions and files stay within stated sizes

A function in the manager SHALL NOT exceed 100 lines, and a non-test file SHALL NOT exceed 600 lines. Generated files are exempt. The first task measures the manager and may revise these two numbers in `design.md` D11 before they bind.

#### Scenario: A function grows past the limit

- **WHEN** a change makes a function longer than the limit
- **THEN** the size check fails and names the function

### Requirement: The merged structure has no exception

The checks MAY read a baseline of known violations while the refactor is in progress. The merged checks SHALL read none, and SHALL have no path that accepts a listed violation.

#### Scenario: A baseline entry is fixed and left listed

- **WHEN** a violation named in the baseline no longer occurs
- **THEN** the check fails until the entry is removed

#### Scenario: After the merge

- **WHEN** the change has merged
- **THEN** no baseline file exists and the check has no option to read one

### Requirement: The rules are stated once and reach every author

The table of modules, layers and allowed edges SHALL exist once, as data. The import check, the rule a person or an agent reads, and the review SHALL all read that one table.

A hands-on session, a role agent and the fixing loop SHALL be given the same rule and the same commands to run.

#### Scenario: The table changes

- **WHEN** an allowed edge is added to the table
- **THEN** the import check accepts it and the printed rule shows it, with no second edit

#### Scenario: A fixing round meets a violation

- **WHEN** the import check fails on a pull request the fixing loop is working
- **THEN** the violation is a work item of that round

### Requirement: Nothing an adopter observes changes

The structural move SHALL alter no CRD field, no HTTP route or response, no chart value and no adapter or runtime contract. The bundled conversation-input migration is the one exception to the stored-record shape, and it is one-way.

#### Scenario: A recorded response is compared

- **WHEN** a route listed in the action table is called after the change
- **THEN** its response matches the response recorded before the change

#### Scenario: An older manager reads newer state

- **WHEN** the manager is rolled back to the version before this change
- **THEN** it reads every record the newer version wrote

#### Scenario: A rolled-back manager does not recover migrated inputs

- **WHEN** the manager is rolled back after inputs moved to the convoy queue
- **THEN** those inputs stay on the queue, because the migration is one-way
