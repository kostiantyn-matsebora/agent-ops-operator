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

#### Scenario: The two loops are in different states

- **WHEN** the testing phase is capped and the fixing loop is running
- **THEN** each carries its own label and neither label is read for the other

## MODIFIED Requirements

### Requirement: The testing station loops until the tests pass, within its own budget

Each round SHALL run the three tiers, then fix or write according to the result, then
run the tiers again. The station SHALL have a budget of 5 rounds, counted apart from the
fixing loop's rounds.

The testing phase's own keep-going command SHALL extend a capped testing station by another 5 rounds. The fixing loop's keep-going SHALL NOT extend it and the testing phase's SHALL NOT extend the fixing loop.

A round in which no model ran SHALL spend nothing. A round that changes nothing SHALL
end the station early.

#### Scenario: The budget is spent

- **WHEN** the fifth testing round ends with a tier still failing
- **THEN** the station ends with its budget spent, the issue label becomes `station:stalled` and the report names the failing tier

#### Scenario: A round in which no model ran

- **WHEN** a round ends without a model having run
- **THEN** the round is not counted against the budget

#### Scenario: A round that changes nothing

- **WHEN** a round ends with the tree unchanged and a tier still failing
- **THEN** the station ends early, because the next round would read the same tree

#### Scenario: Keep-going extends the budget

- **WHEN** a person gives the testing keep-going command on a capped testing station
- **THEN** another 5 rounds are allowed, the label is consumed and the fixing loop's budget is unchanged

#### Scenario: The fixing loop's keep-going does not reach the testing phase

- **WHEN** a person gives the fixing loop's keep-going command while the testing station is capped
- **THEN** the testing station stays capped
