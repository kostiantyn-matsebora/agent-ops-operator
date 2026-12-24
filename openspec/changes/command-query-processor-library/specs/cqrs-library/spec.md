## Purpose

A library the components share for running commands and queries. It is
seven modules:

- `cqrs` — the shared contracts, middleware and client.
- `cqrs-command` — the command processor.
- `cqrs-query` — the query processor.
- `cqrs-command-nats` — the async transport extension.
- `cqrs-http` — the inbound HTTP transport.
- `cqrs-test` — the test harness the processors' suites share.
- `cqrs-ctrlruntime` — the controller-runtime binding for reconcile handlers.

The processors are the public nouns. The async transport is the command
module's implementation. The HTTP transport is its own module, not embedded
in the processors.

## ADDED Requirements

### Requirement: The processor modules have no third-party dependency
The `cqrs`, `cqrs-command`, `cqrs-query`, `cqrs-http` and `cqrs-test` modules
SHALL import only the standard library. Anything that needs a third-party
package, such as a messaging-broker backend, SHALL be a separate module
(`cqrs-command-nats`).

A component that imports only the stdlib modules SHALL NOT gain a
third-party dependency from them.

#### Scenario: The processor modules build on the standard library alone
- **WHEN** the dependency list of `cqrs`, `cqrs-command`, `cqrs-query`, `cqrs-http` or `cqrs-test` is taken
- **THEN** the list is empty

#### Scenario: A stdlib-only component stays stdlib-only
- **WHEN** a component that had no third-party dependency imports the processor modules
- **THEN** its module still lists no third-party dependency

### Requirement: Moving the async machinery into the library changes no behaviour
The async machinery — its task model, consumer pool, memory and broker
transports and conformance suite — SHALL pass the same tests before and
after it moves into the library.

#### Scenario: The conformance suite passes on both transports after the move
- **WHEN** the conformance suite runs against the memory and broker transports from the library
- **THEN** every scenario that passed before the move passes

### Requirement: A query runs through a separate query processor module
A query SHALL be a typed request with one registered handler. The query
processor SHALL return the handler's data. A query handler SHALL NOT write
state.

The query processor SHALL live in a module that does not depend on the
command processor module, so a query handler cannot reach the command
processor. A query SHALL NOT be delivered through the async transport,
retried or recorded as a task.

#### Scenario: A query returns the handler's data
- **WHEN** a registered query is executed
- **THEN** the call returns the handler's data

#### Scenario: A query handler cannot send a command
- **WHEN** a query handler is registered
- **THEN** its module has no dependency on the command processor, so it has no access to it

#### Scenario: A query leaves no task
- **WHEN** a query is executed
- **THEN** the async transport holds no task for it

### Requirement: A component imports the library, never another component's internals
A component SHALL use the library through its published module path. A component
SHALL NOT import another component's `internal` package.

#### Scenario: A cross-component internal import fails the build
- **WHEN** a component imports another component's `internal` package
- **THEN** a check fails and names the import

#### Scenario: The library is a versioned module
- **WHEN** a component requires the library
- **THEN** it requires a tagged version, and a local build may use a workspace file that no image build reads

### Requirement: The processors take an ordered middleware chain
Both processors SHALL accept an ordered middleware chain declared at
construction. A middleware SHALL wrap every handler the processor runs,
synchronous and asynchronous alike. The library SHALL ship recovery,
timeout and logging middleware, all standard-library-only.

For an asynchronous command the chain SHALL wrap the handler at consumer
dispatch time. The consumer pool's own handler timeout SHALL remain in
force beside it.

#### Scenario: A middleware wraps a sync handler
- **WHEN** a processor is built with a middleware and a sync command is sent
- **THEN** the middleware runs around the handler in the calling process

#### Scenario: A middleware wraps an async handler at dispatch
- **WHEN** a processor is built with a middleware and an async command is claimed by a consumer
- **THEN** the middleware runs around the handler on the consuming replica

#### Scenario: A panicking handler is recovered
- **WHEN** a handler panics under the recovery middleware
- **THEN** the call returns an internal error and the process survives

### Requirement: The library includes a typed client of the manager
The library SHALL provide a typed sender of the same commands and queries
to the manager, replacing a component's hand-written client. The client
SHALL speak the manager's existing route wire shapes. It SHALL NOT
introduce a uniform envelope.

#### Scenario: A component sends through the library's client
- **WHEN** a component sends a command or query to the manager
- **THEN** it calls the library's typed client, and the request carries the route's own path and body shape

#### Scenario: An HTTP error becomes a typed refusal
- **WHEN** the manager answers a command or query with an error status
- **THEN** the client returns a typed error carrying the route's error code, never a raw status or body

### Requirement: The inbound HTTP transport is a separate shared module
The library SHALL provide an inbound HTTP transport in a module separate
from the processors. It SHALL serve registered commands and queries: decode
the request, call the processor, encode the response.

It SHALL map a refusal code to an HTTP status, answer an async command
accepted with a link to its status, and serve the execution-status tracking
endpoint.

Each route SHALL declare a binding that preserves its wire shape. The
transport SHALL NOT impose a uniform envelope. Auth SHALL remain the
component's own.

#### Scenario: A sync command route serves its result
- **WHEN** a request reaches a sync command binding and the handler succeeds
- **THEN** the transport answers with the route's own response shape and status

#### Scenario: An async command route answers accepted with a status link
- **WHEN** a request reaches an async command binding and the command is posted
- **THEN** the transport answers 202 Accepted with a Location link to the execution's status

#### Scenario: A binding preserves its wire shape
- **WHEN** a route's recorded response is compared after the conversion
- **THEN** the binding produces the same shape and status the action table records

### Requirement: The library defines the base command, query and responses
The library SHALL define a base command, a base query, a sync result, an
async execution handle and a query response.

A trigger SHALL build the command or the query and SHALL read the
response. A handler SHALL receive only the typed PAYLOAD and return a typed
result — no context and no meta. A handler SHALL be unaware of its
surroundings and wiring.

The processor and middleware SHALL own the context and the Meta (command
id, key, correlation id).

Infra logic that needs context or meta SHALL live in the processor when it
is generic, and in middleware when it is specific. It SHALL NOT live in the
handler.

The call SHALL carry the typed PAYLOAD only — no context, no meta, no queue,
no kind. The payload's TYPE SHALL be the routing key.

The registry SHALL be keyed by type, inferred from the handler's input.
There SHALL NOT be a string kind the caller keeps in sync with the payload.

The processor SHALL derive the Meta itself:

- the ordering key from the `Route` extractor
- a command id (the transport's idempotency key, else generated)
- a correlation id from the transport's trace context

A query call SHALL carry its params payload only. A paginated result SHALL
report its own page, which the response echoes.

`Send` SHALL return the handler's typed result, or a refusal. `Post` SHALL
return an execution handle carrying the command execution identifier to
read status back. There SHALL NOT be a single sum-type command response
the caller branches on.

A query response SHALL carry its data and the page it returns, with the
total. A refusal SHALL carry an error and SHALL NOT carry data.

An error SHALL carry a code and a detail. The code SHALL be one of:
`not_found`, `precondition_failed`, `forbidden`, `conflict`, `unavailable`,
`invalid_command`, `internal`.

#### Scenario: A handler receives the payload only
- **WHEN** a command or query handler runs
- **THEN** it receives the typed payload, with no context and no meta, and the processor owns the context and the Meta

#### Scenario: The type is the routing key
- **WHEN** a handler is registered and a command of its input type is sent
- **THEN** the processor routes by the payload's type, with no string kind supplied by the caller

#### Scenario: The queue never leaves the transport
- **WHEN** a command is posted async
- **THEN** the processor submits to its bound queue, and the transport owns the queue's broker shape

#### Scenario: A sync command returns its result
- **WHEN** a sync command succeeds
- **THEN** `Send` returns the handler's typed result

#### Scenario: An async command returns an execution handle
- **WHEN** an async command is accepted
- **THEN** `Post` returns an execution handle carrying the command execution identifier

#### Scenario: A refusal carries an error and no result
- **WHEN** a handler refuses a command
- **THEN** the call returns an error with a code from the closed set and no result

#### Scenario: A query response carries a page
- **WHEN** a query returns a list
- **THEN** the response carries the data, the limit, the offset and the total

#### Scenario: The error code set is closed
- **WHEN** a handler returns an error
- **THEN** its code is one of the closed set, and the library refuses a code outside it

### Requirement: The query processor exposes a streaming contract
The query processor SHALL expose a streaming contract `ExecuteStream` beside
`Execute`. A streaming query SHALL deliver events over a feed the caller
ranges, and the feed SHALL close when the query ends or the connection
context stops.

#### Scenario: A streaming query delivers events over a feed
- **WHEN** a streaming query is executed
- **THEN** its events arrive over the returned feed, and the feed closes when the query ends

#### Scenario: A stopped connection context ends the feed
- **WHEN** the connection context of a streaming query is cancelled
- **THEN** the feed closes

### Requirement: The test harness wires the processors for handler tests
The `cqrs-test` module SHALL provide a wired harness — a command processor
over the in-memory transport, a query processor, middleware and registration
helpers — so a handler test is mode-agnostic.

#### Scenario: A handler test runs through the harness
- **WHEN** a handler test creates a command or query and calls the harness
- **THEN** the handler runs on the payload and the result is returned without the test naming a transport

### Requirement: The controller-runtime binding registers reconcile handlers
The `cqrs-ctrlruntime` module SHALL register reconcile handlers on the
command processor through controller-runtime, keeping the handler pure.

#### Scenario: A reconcile handler is registered through the binding
- **WHEN** a reconcile handler is registered through `cqrs-ctrlruntime`
- **THEN** it runs on the command processor under the controller-runtime lifecycle
