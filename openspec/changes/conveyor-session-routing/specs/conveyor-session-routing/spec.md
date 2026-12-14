## Purpose

How a command reaches the remote session that holds a change's context. It owns the record binding a change to its sessions, the delivery of a command to one, the reading of liveness, and what happens when a session is gone.

## ADDED Requirements

### Requirement: Every remote session is bound to its change on GitHub

When a session is started for a change, the conveyor SHALL record a binding on the change's tracking issue. The binding SHALL carry the session's id, its station (`implement`, `test` or `archive`), when it started and which pull request it works on, once that exists.

The binding SHALL live on GitHub, so that any workflow run on any runner can read it. It SHALL NOT live in a workflow's memory, a runner's disk or a session's own state.

A binding SHALL be written by the workflow that fired the session and by nothing else. A session SHALL NOT write or alter its own binding.

One change MAY hold one binding per station at a time. Starting a new session for a station SHALL replace that station's binding and keep the old one readable as history.

The conveyor SHALL NOT end the superseded session. It stays running but is no longer addressed.

#### Scenario: A session is fired

- **WHEN** the workflow fires a session for the implement station of a change
- **THEN** the tracking issue carries one binding naming that session, the `implement` station and the start time

#### Scenario: A station is fired again

- **WHEN** a session is fired for a station that already has a binding
- **THEN** the station's binding names the new session and the previous one stays readable as history

#### Scenario: A session tries to write its own binding

- **WHEN** a session posts text shaped like a binding
- **THEN** it is not read as one, since only the workflow's own record is trusted

### Requirement: A command is delivered to the live session of its station

A command that needs a model SHALL be delivered to the bound session of the station it belongs to, when that session is alive. It SHALL NOT start a new session in that case.

| Command | Station it reaches |
|---|---|
| fix on the fixing loop | implement |
| test, test-keep-going, test-stop, test-restart on the testing phase | test |
| keep-going on the fixing loop | implement |
| archive | archive |

The delivered message SHALL carry the command, the pull request and the head it concerns, and who gave it. When the command came as a comment, the message SHALL also carry that person's context, marked as their words. It SHALL NOT carry a credential.

The message SHALL be plain text of this grammar, one `key: value` line each in this order, then an optional context block:

```
conveyor-command: <command from the closed list>
pull-request: <number>
head: <commit sha>
given-by: <login>
via: <label|comment>
--- context from <login>, written by them, not by the conveyor ---
<their words, capped in length>
--- end of context ---
```

The command SHALL come from the closed list of `conveyor-commands`, never from a comment's text. The context block SHALL be present only when `via` is `comment` and the writer gave words, and its text SHALL be cut at the length cap.

Delivery SHALL be authorized exactly as the command is. A command that would be refused as a label or a comment is refused here, before anything is sent.

#### Scenario: A fix command with a live implement session

- **WHEN** a writer gives the fix command and the change's implement session is alive
- **THEN** one message naming the command, the pull request and the head is posted to that session and no new session starts

#### Scenario: A command from somebody without write access

- **WHEN** a person without write access gives a command
- **THEN** nothing is delivered and a comment says who may give it

#### Scenario: Context from a comment is delivered

- **WHEN** a writer comments a command with context and the session is alive
- **THEN** the message carries the context, marked as that writer's words

#### Scenario: A message never carries a credential

- **WHEN** a message is built for a session
- **THEN** it contains no token, key or secret value

### Requirement: One decision function answers fire, gate and deliver

The choice between delivering to a live session, starting a new one and falling back SHALL be made by the `command` decision in `conveyor.py`. That is the module that already answers `fire` and `gate`. No workflow SHALL decide it.

#### Scenario: A workflow needs the answer

- **WHEN** a workflow must choose between delivery, a new session and the fallback
- **THEN** it asks `conveyor.py` for the `command` decision and does what it answers

### Requirement: Liveness is read, and a gone session is never assumed alive

Liveness SHALL be read only from the delivery attempt's own answer, and no probe SHALL precede it. A session whose liveness cannot be determined SHALL be treated as gone.

A delivery that the platform refuses or that reports no such session SHALL mark that station's binding gone.

A binding older than its station's age bound SHALL be treated as gone without a delivery being attempted.

The age bound is the named constant `SESSION_AGE_BOUND` in `conveyor.py`, one value per station. The first task's spike confirms or replaces these provisional defaults:

| Station | Default |
|---|---|
| `implement` | 12 hours |
| `test` | 6 hours |
| `archive` | 2 hours |

#### Scenario: The binding is older than its age bound

- **WHEN** the bound session's binding is older than its station's age bound
- **THEN** the binding is marked gone, no delivery is attempted and the command takes the fallback

#### Scenario: The session has ended

- **WHEN** the bound session no longer exists
- **THEN** the binding is marked gone and the command takes the fallback

#### Scenario: Liveness cannot be read

- **WHEN** the platform does not answer
- **THEN** the session is treated as gone and the comment on the change says delivery was not attempted

### Requirement: A command with no live session falls back and says so

When no live session is bound to the station, the command SHALL take the path it took before this capability. The fixing loop SHALL run its own fixer, and a station that needs a session SHALL start a new one.

One comment on the change SHALL say that the command went to a new session or the fixer, and why.

A fallback SHALL NOT be silent, and a command SHALL NOT be dropped.

#### Scenario: The implement session is gone

- **WHEN** a writer gives the fix command and the implement session is gone
- **THEN** the fixing loop runs as before and one comment says no live session was found

#### Scenario: Nothing was ever started remotely

- **WHEN** a change was implemented on a workstation and a writer gives the fix command
- **THEN** the fixing loop runs as before and no delivery is attempted

### Requirement: Delivery uses a credential a session never holds

The credential that posts into a session SHALL be the repository secret `CONVEYOR_CLOUD_TOKEN`, read by the delivery step only. A session, a model step or a step that runs code from the pull request SHALL NOT see it.

The secret's name is fixed. The form of the credential it holds is provisional until the first task's spike settles it.

#### Scenario: A model step runs in the same job

- **WHEN** a job runs both the delivery and a model step
- **THEN** the credential is present for the delivery step alone
