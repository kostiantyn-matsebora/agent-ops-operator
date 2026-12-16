## MODIFIED Requirements

### Requirement: /exit is a task and the reply means accepted

A `/exit` typed in a conversation's thread SHALL arrive as a reply signal, a chat signal carrying the conversation's `correlationId` and `conversationId`. The manager SHALL accept it and enqueue one `exit` task on the
conversation's root key, the ordering key of the conversation's root as
`async-operations` defines it. The pod SHALL be deleted when the task runs.

The accept reply SHALL be `202` with the invocation id and the task id, as
`async-operations` states. It means accepted, not that the pod is gone. The
reply to the person on the thread, stating what happens to the conversation's
memory, SHALL be posted when the task has run.

The `exit` handler SHALL be idempotent. A task delivered twice on a conversation
with no pod SHALL report that there was nothing to release and succeed.

#### Scenario: An exit is accepted before it is done

- **WHEN** `/exit` is sent in an idle conversation's thread
- **THEN** the reply signal is accepted
- **AND** an `exit` task is enqueued
- **AND** the pod is deleted when the task runs

#### Scenario: A redelivered exit changes nothing twice

- **WHEN** an `exit` task is delivered a second time after its pod was already deleted
- **THEN** the task succeeds, reports there was nothing to release, and no error is raised
