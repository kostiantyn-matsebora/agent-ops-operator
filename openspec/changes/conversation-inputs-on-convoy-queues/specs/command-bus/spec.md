## ADDED Requirements

### Requirement: The conversation input family is durable and never dropped
An input is a person's message and SHALL NOT be derivable from anything else.
The bus SHALL keep an input until it is settled or its conversation is deleted.

An input SHALL NOT expire. A failed delivery SHALL be retried after a delay and
SHALL NOT end in the dead-letter drop.

A backend that does not keep messages across a restart SHALL declare that, and
SHALL NOT be offered for an install that serves more than one replica.

#### Scenario: A waiting input survives a restart
- **WHEN** an input is waiting and the bus and the manager both restart
- **THEN** the input is still waiting afterwards and is delivered once

#### Scenario: A waiting input does not expire
- **WHEN** an input stays unclaimed for longer than the retention of every other queue
- **THEN** it is still waiting and is delivered once the conversation can run it

#### Scenario: A failed delivery is retried and never dropped
- **WHEN** a claimed input is failed more times than any other queue allows
- **THEN** it is still waiting, redelivered after a delay

### Requirement: An input is not redelivered while its run may still be running
A claimed input SHALL NOT be delivered a second time while its run is still
allowed to be running. The wait before the bus redelivers a conversation's input
SHALL be longer than the longest run the runtime permits.

#### Scenario: A long run is not redelivered
- **WHEN** a run lasts longer than the ack wait of any other queue
- **THEN** its input is not delivered again before the run reports

#### Scenario: A pod that dies releases its input
- **WHEN** the pod running an input is gone
- **THEN** the input is failed with a delay and delivered again, without waiting for the redelivery wait

### Requirement: A claim can be scoped to one key
A backend SHALL offer a claim scoped to one key of a queue. It SHALL return
only that key's next message, and SHALL NOT return a message of another key.
While one of that key's messages is in flight it SHALL return nothing.

For the conversation input family the key is the conversation's name. The
claim and the purge below are scoped by that same key.

#### Scenario: A key-scoped claim ignores other keys
- **WHEN** keys A and B both have a waiting message and a claim is scoped to B
- **THEN** it returns B's message and A's stays waiting

#### Scenario: One message in flight per key
- **WHEN** a key's message is claimed and a second claim is scoped to the same key
- **THEN** the second claim returns nothing until the first is settled or failed

### Requirement: A submit is idempotent by its command id
A submit SHALL carry a command id. The bus SHALL create no second message for
a command id it already holds within its dedup window.

The id is the caller's idempotency key. A caller whose input has a
deterministic identity of its own SHALL use that identity.

The dedup window of the conversation input family SHALL outlast the longest
retry of a submit. A repeat after the window is not guaranteed to be caught.

#### Scenario: The same signal delivered twice leaves one input
- **WHEN** an input is submitted twice with one command id
- **THEN** one message is waiting and it is delivered once

#### Scenario: An input from a delivered signal uses its payload key
- **WHEN** a signal is delivered twice and each delivery submits the input derived from it
- **THEN** both submits carry the key of the input's stored payload as the command id, and one input is waiting

#### Scenario: An input with no signal behind it uses its own id
- **WHEN** an input is created by a command, an `invoke` or a member result
- **THEN** its command id is the input's own id, which is the same on every retry of that submit

#### Scenario: Different command ids are different inputs
- **WHEN** two inputs are submitted for one conversation with different command ids
- **THEN** both are waiting, in submit order

### Requirement: Deleting a conversation purges its inputs
Deleting a conversation SHALL discard the inputs still waiting for it and
remove its convoy queue.

The purge SHALL be scoped to that conversation's key. It SHALL NOT discard
another conversation's inputs.

Closing a conversation SHALL NOT discard its inputs.

A purge SHALL NOT record a success for any input it discards.

#### Scenario: Delete discards waiting inputs
- **WHEN** a conversation with two waiting inputs is deleted
- **THEN** its convoy queue no longer exists and neither input is reported as settled

#### Scenario: Delete leaves other conversations alone
- **WHEN** conversation A is deleted while conversation B has a waiting input
- **THEN** B's input is still waiting

#### Scenario: Close keeps waiting inputs
- **WHEN** a conversation with a waiting input is closed and then reopened
- **THEN** the input is still waiting and runs after the reopen
