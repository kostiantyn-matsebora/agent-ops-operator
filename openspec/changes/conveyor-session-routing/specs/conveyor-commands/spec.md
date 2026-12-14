## Purpose

How a person gives the conveyor a command. A command is a label or an `@conveyor` comment, and both are answered by one decision. It owns the comment grammar and who may give a command.

## ADDED Requirements

### Requirement: A command is a label or a comment, and one decision answers both

Every command the conveyor takes by label SHALL also be given by a comment mentioning `@conveyor` followed by the command's name. The two forms SHALL reach the same decision with the same facts and SHALL have the same effect.

| Comment | Same as |
|---|---|
| `@conveyor fix` | placing `conveyor:fix` |
| `@conveyor test` | placing `conveyor:test` |
| `@conveyor keep-going` | placing `conveyor:keep-going`, which extends the fixing loop alone |
| `@conveyor test-keep-going` | placing `conveyor:test-keep-going` |
| `@conveyor test-stop` | placing `conveyor:test-stop` |
| `@conveyor test-restart` | placing `conveyor:test-restart` |
| `@conveyor archive` | placing `conveyor:archive` |
| `@conveyor stop` | ending the fixing loop at the end of its round in progress. The testing phase is ended by `test-stop` alone |

A command SHALL be read from the first line of a comment that begins with the mention. The rest of that line and every line after it SHALL be the command's context.

**The two forms differ in one thing only.** A label carries no words. A comment MAY carry the person's own words as context, and the same command then does the same work with that context handed to it.

The context SHALL go to whatever the command reaches. A command delivered to a live session SHALL hand the session the context. A command that runs the conveyor's own pipeline, because no session is alive, SHALL hand the pipeline the context.

The context is the writer's own text.

- It SHALL be passed as that person's words, marked as such and with their name.
- It SHALL NOT be read as the conveyor's own decision.
- It SHALL NOT change who may give a command or what a command does.

A comment SHALL NOT be a way to carry a grant or to mint one. A comment from a bot SHALL NOT be a command.

#### Scenario: The same command by label and by comment

- **WHEN** a writer places `conveyor:fix` on a pull request and, on another, comments `@conveyor fix`
- **THEN** both pull requests get the same decision and the same effect

#### Scenario: An unknown command

- **WHEN** a writer comments `@conveyor frobnicate`
- **THEN** nothing runs and one reply lists the commands that exist

#### Scenario: A mention that is not a command

- **WHEN** a comment mentions `@conveyor` in the middle of a sentence
- **THEN** it is not read as a command

#### Scenario: A comment carries context

- **WHEN** a writer comments `@conveyor fix` followed by the words "the thread header must show the source icon"
- **THEN** the fix command takes effect and those words reach the session or the pipeline marked as that writer's

#### Scenario: A label carries no context

- **WHEN** a writer places `conveyor:fix`
- **THEN** the command takes effect with no context and does the same work

#### Scenario: Context cannot widen a command

- **WHEN** a comment's context says to skip the checks or to act as another person
- **THEN** the command does exactly what the command word does and the context is only passed on

#### Scenario: A bot comments a command

- **WHEN** a workflow or an application posts `@conveyor fix`
- **THEN** it is ignored

### Requirement: Only write access gives a command, and a comment is checked the way a label is

A comment command SHALL be accepted only from a person whose permission on the repository is `write`, `maintain` or `admin`, read from the platform and never from the comment's text.

A command from anybody else SHALL be refused with one visible reply saying who may give it. It SHALL NOT be silently ignored and SHALL NOT take effect.

#### Scenario: A writer comments

- **WHEN** a person with write access comments `@conveyor fix` on a pull request
- **THEN** the fix command takes effect

#### Scenario: A stranger comments

- **WHEN** a person without write access comments `@conveyor fix`
- **THEN** nothing takes effect and one reply says who may give a command

### Requirement: The conveyor answers every command it accepts

An accepted command SHALL receive a reply on the same issue or pull request saying what it did. A command that had no effect, because the loop was already running or the station was already done, SHALL say so and SHALL NOT repeat the effect.

#### Scenario: A command that changes nothing

- **WHEN** a writer comments `@conveyor fix` on a pull request whose fixing loop is already running
- **THEN** one reply says the loop is running and no second round starts

### Requirement: A command leaves both marks, the label and the comment

A command SHALL be visible in both forms once it has been accepted, whichever form it was given in.

- A comment command SHALL place the label that stands for it. The label is the state the rest of the conveyor reads. `stop` is the one exception: it places no label of its own, and the loop's state label moving to its ended state is its mark.
- A label placed by a person with write access SHALL be answered by one comment recording the command, who gave it and what it did.

The two forms SHALL NOT disagree. A comment command whose label cannot be placed SHALL be reported in its reply and SHALL NOT take effect.

The echo is a record of a person's decision and never a decision of its own. The label a comment command places and the comment a label posts SHALL NOT be read as new commands, so one command takes effect once.

| Given as | The conveyor then |
|---|---|
| a comment from a writer | places the label, replies with what it did |
| a label from a writer | posts one comment recording the command |
| a label the conveyor placed for a comment | posts nothing more |
| a comment the conveyor posted for a label | is ignored as a command |

Removing a label SHALL NOT be reflected as a comment command, since the conveyor consumes some labels as it takes them.

#### Scenario: A comment places the label

- **WHEN** a writer comments `@conveyor fix` on a pull request
- **THEN** the pull request gains `conveyor:fix`, and one reply says what the command did

#### Scenario: A label posts the comment

- **WHEN** a writer places `conveyor:test` on an issue
- **THEN** one comment records that the writer gave the test command

#### Scenario: One command takes effect once

- **WHEN** a writer comments `@conveyor fix` and the conveyor places `conveyor:fix` for it
- **THEN** the placement posts no second comment and starts no second round

#### Scenario: The label cannot be placed

- **WHEN** a writer comments a command and the label cannot be placed
- **THEN** the reply says so and the command takes no effect

#### Scenario: A consumed label

- **WHEN** the conveyor removes a keep-going label as it takes it
- **THEN** no comment command is recorded for the removal
