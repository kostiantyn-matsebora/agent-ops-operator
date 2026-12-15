## ADDED Requirements

### Requirement: The testing phase is started and steered by its own commands

The testing phase SHALL be started by a person's `conveyor:test` command and by nothing a workflow decides alone. The standing instruction SHALL still start it for a change that carries one, since a standing instruction is that person's command carried.

The phase SHALL take its own commands.

| Command | Effect |
|---|---|
| `conveyor:test` | starts the testing phase on the change's current head |
| `conveyor:test-keep-going` | grants another set of testing rounds |
| `conveyor:test-stop` | ends the phase at the end of the round in progress |
| `conveyor:test-restart` | judges the head again from the first round |

Each SHALL also be given as a comment, as the conveyor's commands are.

The testing phase's labels SHALL sit on a prefix of their own, apart from the fixing loop's labels. Reading the testing phase's state SHALL NOT require reading the fixing loop's.

#### Scenario: A writer starts the phase

- **WHEN** a writer places `conveyor:test` on a change's issue
- **THEN** the testing phase starts on the pull request's current head and its own state label appears

#### Scenario: The phase is stopped

- **WHEN** a writer gives the stop command during a round
- **THEN** the round finishes, no further round starts and the report says it was stopped by a person

#### Scenario: The phase is restarted

- **WHEN** a writer gives `conveyor:test-restart` on a change whose testing phase has ended or has a stale head
- **THEN** the phase judges the current head again from the first round, the round count returns to zero and the stage reads queued

#### Scenario: The two loops are in different states

- **WHEN** the testing phase is capped and the fixing loop is running
- **THEN** each carries its own label and neither label is read for the other

### Requirement: The testing phase is visible on the pull request

A reader of a pull request SHALL be able to tell where the testing phase stands without opening the issue or a log.

The pull request SHALL carry two things.

- The testing loop's state label, one of the `testloop:*` labels, so the state can be filtered and read at a glance.
- One summary comment, updated in place and never repeated, that states the stage, the round and the result of each tier.

The stage SHALL be one of these.

| Stage | Meaning |
|---|---|
| queued | the phase is started and no round has begun |
| running tiers | a round is running the unit, system or e2e tier |
| writing tests | the tester is adding missing tests |
| fixing | the code is being corrected after a failing tier |
| waiting on a person | an answer is owed |
| passed, capped or stopped | the phase has ended, and how |

Each stage maps to exactly one label. The label is coarser than the stage.

| Stage | Label |
|---|---|
| queued | `testloop:running` |
| running tiers | `testloop:running` |
| writing tests | `testloop:running` |
| fixing | `testloop:running` |
| waiting on a person | `testloop:waiting` |
| passed | `testloop:passed` |
| capped | `testloop:capped` |
| stopped | `testloop:stopped` |

The summary SHALL name the head it judged. It SHALL say the head is stale once a later head exists.

The state SHALL change on the pull request when the phase changes, and SHALL NOT lag the issue's label.

#### Scenario: A round is running

- **WHEN** the testing phase is running the system tier on round 2 of 5
- **THEN** the pull request carries `testloop:running` and its summary comment says the stage is running tiers, round 2 of 5, with the unit tier's result

#### Scenario: The phase ends

- **WHEN** the budget is spent with a tier failing
- **THEN** the pull request's label is `testloop:capped` and the same summary comment, edited in place, names the failing tier and the command that grants more

#### Scenario: A new head arrives

- **WHEN** a commit is pushed after the summary was written
- **THEN** the summary says it judged an earlier head and the phase is shown as queued or waiting on a person

#### Scenario: The summary is not duplicated

- **WHEN** the phase moves through five rounds
- **THEN** the pull request holds one summary comment, edited each time

## MODIFIED Requirements

### Requirement: The testing station loops until the tests pass, within its own budget

Each round SHALL run the three tiers, then fix or write according to the result, then
run the tiers again. The phase SHALL have a budget of 5 rounds, counted apart from the
fixing loop's rounds.

The testing phase's own keep-going command SHALL extend a capped testing phase by another 5 rounds. The fixing loop's keep-going SHALL NOT extend it and the testing phase's SHALL NOT extend the fixing loop.

A round in which no model ran SHALL spend nothing. A round that changes nothing SHALL
end the phase early.

#### Scenario: The budget is spent

- **WHEN** the fifth testing round ends with a tier still failing
- **THEN** the phase ends with its budget spent, the issue label becomes `station:stalled`, the pull request's label becomes `testloop:capped` (the first is the issue's station state, the second the testing loop's own) and the report names the failing tier

#### Scenario: A round in which no model ran

- **WHEN** a round ends without a model having run
- **THEN** the round is not counted against the budget

#### Scenario: A round that changes nothing

- **WHEN** a round ends with the tree unchanged and a tier still failing
- **THEN** the phase ends early, because the next round would read the same tree

#### Scenario: Keep-going extends the budget

- **WHEN** a person gives the testing keep-going command on a capped testing phase
- **THEN** another 5 rounds are allowed, the label is consumed and the fixing loop's budget is unchanged

#### Scenario: The old keep-going label on a capped testing phase

- **WHEN** a writer places `conveyor:keep-going` on an issue whose testing phase is capped
- **THEN** the testing phase stays capped and one reply names `conveyor:test-keep-going` as the command that extends it

#### Scenario: The fixing loop's keep-going does not reach the testing phase

- **WHEN** a person gives the fixing loop's keep-going command while the testing phase is capped
- **THEN** the testing phase stays capped
