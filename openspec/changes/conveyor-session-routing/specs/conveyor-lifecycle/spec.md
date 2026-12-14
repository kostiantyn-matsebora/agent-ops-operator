## Purpose

How a conveyor loop is bounded, extended and routed. It owns each loop's round bound, its extending label, and the rule that one decision function answers every start, gate and delivery.

## ADDED Requirements

### Requirement: A command or label that needs a model reaches the live session first

A label or command that starts model work on a change SHALL be offered to the change's live remote session before a new session or the Actions fixer is used. The routing is owned by `conveyor-session-routing`.

The decision whether to deliver, start or fall back SHALL be made by the one decision function that already answers `fire` and `gate`. No workflow SHALL decide it.

#### Scenario: One function decides

- **WHEN** a label and a comment command give the same instruction with the same facts
- **THEN** the function answers the same delivery decision for both

## MODIFIED Requirements

### Requirement: An unattended loop is bounded, and extended by one consumed label

The number of rounds an unattended fixing loop may run without a person SHALL
be a named constant with a stated default. Reaching it SHALL end the loop with
a summary saying so and naming what remains.

A stated label SHALL grant another set of rounds and SHALL be REMOVED when it
takes effect.

Each loop SHALL have its own bound and its own extending label. The fixing loop's keep-going extends the fixing loop alone.

The same grant SHALL be given as a comment command and SHALL take effect once.

**Every round that ran counts, whatever ended it.** A round whose fixing step
reached its time limit SHALL count toward the bound as a landed round does,
and its summary SHALL say it timed out.

A round in which no model ran at all SHALL NOT count, since nothing was spent
on it.

**The bound is enforced BEFORE a round starts.** A round SHALL begin only
while the rounds used are below the ceiling or the extending label stands.
Counting after the fact let the commit a capped round pushed start the next
round through its review's completion.

**A bound is a ceiling on unattended SPEND, not on progress.** A loop that
finds new things each round is working, and one that cannot land the same fix
is not, and neither is distinguishable in advance.

So the bound is generous, visible when reached, and lifted by a person who can
see what the last rounds produced.

A round that ran out of time spent the ceiling exactly as one that landed did.
A loop that times out every round is the one the ceiling exists for.

**Consumed, because a permanent extension is not a decision.** One placement
grants one set, and placing it again is a fresh judgement made with newer
evidence.

#### Scenario: The loop reaches its bound

- **WHEN** the configured number of rounds has run and work remains
- **THEN** the loop stops, and one summary names the rounds used, what was
  fixed, what is disputed, and how to grant more

#### Scenario: Every round times out

- **WHEN** the fixing step reaches its time limit in each of the configured
  number of rounds
- **THEN** the loop stops at the bound exactly as if each had landed, each
  ending summarised as timed out, and a person is told how to grant more

#### Scenario: A review completes after the last round

- **WHEN** the rounds used equal the ceiling and a review completes on the
  pushed head
- **THEN** no round starts and the loop is marked capped

#### Scenario: A person grants another set of rounds

- **WHEN** the extending label is placed on a bounded pull request
- **THEN** the loop runs again for another set, and the label is removed as it
  is taken

#### Scenario: The extending label is placed twice

- **WHEN** a person places the extending label after a previous set was
  exhausted
- **THEN** another set is granted, each placement having granted exactly one

#### Scenario: The grant is given as a comment

- **WHEN** a writer comments the keep-going command on a bounded pull request
- **THEN** one set is granted once, whether or not the label also appears

#### Scenario: The grant is per loop

- **WHEN** the fixing loop's keep-going is given while the testing phase is capped
- **THEN** only the fixing loop is extended

