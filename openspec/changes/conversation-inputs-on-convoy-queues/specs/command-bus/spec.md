## ADDED Requirements

### Requirement: The conversation input family is durable and never dropped silently
An input is a person's message and SHALL NOT be derivable from anything else.
The bus SHALL keep an input until it is settled or its conversation is deleted.

An input SHALL NOT expire. A failed delivery SHALL be retried after a delay, up
to the attempt ceiling the family declares. The last failed attempt SHALL
dead-letter the input and SHALL be reported to the conversation. An input SHALL
NOT be dropped silently.

A backend that does not keep messages across a restart SHALL declare that, and
SHALL NOT be offered for an install that serves more than one replica.

#### Scenario: A waiting input survives a restart
- **WHEN** an input is waiting and the bus and the manager both restart
- **THEN** the input is still waiting afterwards and is delivered once

#### Scenario: A waiting input does not expire
- **WHEN** an input stays unclaimed for longer than the retention of every other queue
- **THEN** it is still waiting and is delivered once the conversation can run it

#### Scenario: A failed delivery is retried up to a ceiling
- **WHEN** a claimed input is failed
- **THEN** it is waiting again after a delay, and its attempt number grows by one

#### Scenario: The last attempt dead-letters loudly
- **WHEN** an input has failed as many times as the family's attempt ceiling
- **THEN** it is dead-lettered, not dropped
- **AND** the conversation records a failed run and the person is told

### Requirement: A held input stays held only while its holder renews
A claimed conversation input SHALL stay claimed while its holder renews the claim. A holder that stops renewing SHALL lose the claim when the bus-wide lease lapses, and the input SHALL then be Ready again.

A lapse with no release call is still a redelivery the bus counts, the same
way a failed delivery is, so it advances the attempt number toward the
family's ceiling.

The family SHALL declare no lease of its own and no ack wait of its own.

A pull request abandoned by its caller SHALL NOT hold a message. A claim that
lands on one SHALL be failed back at once, with no delay.

That claim is a delivery the bus counted, so it counts against the attempt
ceiling like any other. The return itself adds nothing further.

The bus SHALL offer a release operation naming a claimed message's own id
and lease token. The release SHALL fail the claim back at once, with no
wait for the lease to lapse.

The bus's unit is a message. A run is what a holder does with one.

The manager SHALL call the release operation the moment its reconciler
observes the holding pod is gone. A dead pod's input then returns well
inside the lease window, not at its end.

The release is a manager-to-bus call, never a pod-to-manager one. The
manager passes the lease token its own claim already holds — the same
token the input-consumer capability's own "The manager serves the
input-consumer" requirement says SHALL NOT be sent to the pod.

The family SHALL declare the same attempt ceiling and backoff as the other
input queues.

#### Scenario: A long run is held by renewal
- **WHEN** a run lasts longer than the lease and its holder renews throughout
- **THEN** its input is not delivered a second time before the run reports

#### Scenario: An abandoned claim returns
- **WHEN** a claim is held and nobody renews or settles it
- **THEN** the input is Ready again once the lease lapses

#### Scenario: A dropped connection returns the input
- **WHEN** the holder's connection is lost mid-run
- **THEN** the input is Ready again once the lease lapses

#### Scenario: A restarted consumer gets its unit back
- **WHEN** a consumer restarts within the lease and asks with its identity
- **THEN** it receives the unit it already held, and no second claim is made

#### Scenario: A claim landing on an abandoned pull returns at once
- **WHEN** a pull request is cancelled or times out and the bus then answers it with a message
- **THEN** that message is failed back immediately and the next pull can claim it

#### Scenario: A pod that exits after an input arrived gets a new pod
- **WHEN** a pod exits just after an input was submitted for its conversation
- **THEN** the input is Ready and the conversation gets a new pod to run it

#### Scenario: A pod that dies releases its input at once
- **WHEN** the pod running an input is gone
- **THEN** the claim is failed immediately and the input is delivered again, without waiting for the lease

### Requirement: A claim can be scoped to one key
A backend SHALL offer a claim scoped to one key of a queue. It SHALL return
only that key's next message, and SHALL NOT return a message of another key.
While one of that key's messages is in flight it SHALL return nothing.

For the conversation input family the key is the conversation's name. The
claim and the purge below are scoped by that same key.

`GET /work` names the conversation by its `ID`. The manager resolves it to the
record and claims on the record's name.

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
