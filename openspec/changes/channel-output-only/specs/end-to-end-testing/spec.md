## MODIFIED Requirements

### Requirement: The full tier drives the asynchronous flows end to end
The full tier SHALL drive these flows through the real HTTP surface of the
manager and the console, with the task stream observed throughout:

1. a signal opens a conversation, the conversation is closed, and it is then
   deleted
2. a bulk close of N conversations, observed as N independent closes, each with
   an invocation of its own, since the console fans a bulk close out as N
   close commands
3. a cascade delete of a root with closed members, observed in member-first
   order
4. a reply in a bound thread delivered through the Telegram fake Bot API lane,
   and one through the console, each becoming one input through the signal lane
5. the console's stream dropped while entries are produced: after it
   reconnects every message arrived once, in order, and none needed a refresh
6. a manager restart mid-flight that loses no accepted command
7. a reply to a closed conversation, observed as refused with a notice and
   opening no conversation

Each flow SHALL assert on the task read surface and on the conversation
record. A flow SHALL NOT be satisfied by the reply code alone, because a
`202` means accepted.

#### Scenario: A conversation's whole life is observable
- **WHEN** a signal opens a conversation that is then closed and deleted
- **THEN** the task stream shows the ingest, close and delete tasks succeed in order, and the conversation is gone at the end

#### Scenario: A bulk close is N independent closes
- **WHEN** a console closes N conversations in one gesture
- **THEN** each close is accepted with its own invocation id, all succeed independently, and every conversation is `Closed`

#### Scenario: A cascade deletes members first
- **WHEN** a root with closed members is deleted
- **THEN** the log shows each member's `delete` task settle before the root's, and no conversation of the tree remains

#### Scenario: A Telegram message and a console message each become one input
- **WHEN** a reply arrives through the fake Bot API lane and another through the console
- **THEN** each is accepted as a chat signal, each becomes exactly one input of its conversation, and a repeated delivery of either adds no second input

#### Scenario: A dropped console stream loses nothing
- **WHEN** the console's stream drops while messages are produced and the console reconnects
- **THEN** every message the console never acknowledged is offered again, each arrives once in order, and no refresh is needed

#### Scenario: A restart mid-flight loses nothing
- **WHEN** the manager restarts while accepted tasks are queued or running
- **THEN** every accepted task reaches a terminal state and no command is lost or applied twice

#### Scenario: A reply to a closed conversation opens nothing
- **WHEN** a reply is posted for a conversation that has been closed
- **THEN** the surface receives the closed notice, no input is created and no conversation exists beyond those that existed before
