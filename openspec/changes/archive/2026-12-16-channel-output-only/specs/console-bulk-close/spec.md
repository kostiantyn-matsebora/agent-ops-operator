## RENAMED Requirements

- FROM: `### Requirement: Bulk close is the `/close` command, taking its own path`
- TO: `### Requirement: Bulk close is N close commands`

## MODIFIED Requirements

### Requirement: Bulk close is N close commands
Each conversation in the batch SHALL be closed by one call to the close command of `conversation-commands`, issued by the console in the order given.

The console SHALL NOT delete `Conversation` objects, SHALL NOT gain any Kubernetes write path, and SHALL NOT post `/close` text through any channel or signal route.

Consequently every guarantee the close carries SHALL hold unchanged for a bulk close: a farewell is posted to every bound thread, the threads are archived by the `agentops.dev/close-topics` finalizer, the runtime pod and MCP ConfigMap are garbage collected, and freed capacity admits a waiting conversation.

Each call is its own invocation.

#### Scenario: The closed conversation takes the ordinary close path
- **WHEN** a conversation is closed as part of a batch
- **THEN** its bound threads receive the farewell and the `close-topic` operations, exactly as for a typed `/close`

#### Scenario: No Kubernetes write is performed by the console
- **WHEN** a batch close runs
- **THEN** the console issues no write to the Kubernetes API and the conversations are closed by the manager

#### Scenario: The close text is not handed to the agent
- **WHEN** a bulk close closes a conversation
- **THEN** no reply input is appended and no work unit is dispatched, because the console sends a command and posts no text

#### Scenario: Each close is its own command
- **WHEN** a batch closes three conversations
- **THEN** the console sends three close commands, each accepted with its own invocation id and each recording the operator as its actor

### Requirement: Bulk close is a write, gated and attributed
The action SHALL be subject to the same controls as the console's other
writes: authentication, the install-wide write gate, and a forwarded identity to
attribute the write against. Each close SHALL be sent to the manager with that identity as its `actor`, and logged against it.

#### Scenario: A read-only console cannot bulk close
- **WHEN** the console is configured read-only and a close request arrives
- **THEN** the request is refused with 403 and nothing is closed

#### Scenario: An unattributable write is refused
- **WHEN** an authenticated close request carries no forward-auth identity
- **THEN** the request is refused with 403 explaining that the write cannot be attributed

#### Scenario: An unauthenticated request is refused
- **WHEN** an unauthenticated close request arrives
- **THEN** it is refused with 401

#### Scenario: The manager records who ordered each close
- **WHEN** an operator closes a batch
- **THEN** each close command carries the operator's forwarded identity as `actor`
