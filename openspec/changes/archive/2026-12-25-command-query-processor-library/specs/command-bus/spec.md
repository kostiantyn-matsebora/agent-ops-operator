## Purpose

The command processor gives a component one way to run a command, now in
the calling process or later through the async transport, by the contract
the caller chooses. It is the command half of the shared library
(`cqrs-command`). The query half is separate (`cqrs-query`).

## ADDED Requirements

### Requirement: The command processor exposes two contracts
The command processor SHALL expose a sync contract `Send` and an async
contract `Post`. The caller SHALL choose the mode by which contract it
calls. There SHALL NOT be a mode argument and SHALL NOT be a mode flag on
the registration.

A command type SHALL be registered with one handler and an async delivery
policy (`command.Policy`: queue, the `Route` ordering-key extractor, attempts,
dedup window). `Send` SHALL ignore the policy. `Post` SHALL use it.

`Send` SHALL run the handler in the process that called it and SHALL return
the handler's typed result or refusal in the same call. It SHALL NOT use
the async transport and SHALL NOT create a task record.

`Send` is not recorded, so a repeated command id SHALL run its handler
again. A sync handler SHALL therefore be safe to run twice.

`Post` SHALL durably submit the command and SHALL return an execution
handle carrying the command execution identifier. It SHALL answer once the
command is durably accepted, not once it is performed.

#### Scenario: A sync command returns the handler's result
- **WHEN** a command is sent with `Send` and its handler succeeds
- **THEN** the call returns the handler's typed result

#### Scenario: A sync command refuses in the call
- **WHEN** a command is sent with `Send` and its handler refuses it
- **THEN** the same call returns the refusal and no state changed

#### Scenario: A repeated sync command runs again
- **WHEN** a command is sent twice with `Send` under the same command id
- **THEN** its handler runs twice, and nothing deduplicates the second

#### Scenario: A sync command survives a transport outage
- **WHEN** the async transport cannot accept messages and a command is sent with `Send`
- **THEN** the command runs and returns its result

#### Scenario: An async command returns a trackable execution
- **WHEN** a command is posted with `Post`
- **THEN** the call returns an execution handle carrying the command execution identifier

#### Scenario: The caller chooses by contract, not by argument
- **WHEN** a caller sends a command
- **THEN** the mode is the contract it called, and there is no argument or registration flag that changes it

### Requirement: The asynchronous delivery is unchanged
The async transport SHALL deliver a posted command as it does today:

- **regular.** Competing consumers, no ordering across keys.
- **convoy.** One consumer and one message in flight per key, keys in parallel.
- **hand-over.** An adapter reads with peek and acknowledge, a delivery TTL, no transport retry.

The requirements on task states and on the task log apply to the async
path only. A sync command is not a task and SHALL NOT appear in either.

#### Scenario: A convoy command is unchanged
- **WHEN** a command whose policy declares an ordering key is posted
- **THEN** the call answers once it is durably submitted, and the handler runs in the consumer pool, one at a time per key and in order

#### Scenario: A regular command is unchanged
- **WHEN** a command whose policy declares no ordering key is posted
- **THEN** the call answers once it is durably submitted, and the handler runs in the consumer pool with no ordering across keys

#### Scenario: A hand-over command is unchanged
- **WHEN** a hand-over command is posted
- **THEN** the message is read by an adapter, acknowledged, and reported done or failed, and the transport never redelivers it after the acknowledgement

### Requirement: An async execution is trackable to its status
The execution identifier `Post` returns SHALL be readable through the
task-status query. The HTTP accept's `202` and Location link are the
`cqrs-http` inbound transport's requirement, stated there once.

#### Scenario: An execution identifier reads back through the task-status query
- **WHEN** an async command is posted and its execution identifier is read through the task-status query
- **THEN** the query returns the execution's task record
