## ADDED Requirements

### Requirement: A fire records the session as a binding on the issue

When the workflow starts a session for a station, the issue's record of that fire SHALL be the change's binding for that station.

It SHALL carry the session's id, its link, its station and its start time, and the pull request once one exists. The form SHALL be one a later workflow run can read without parsing prose.

The record SHALL still be written once per station fired, and a second fire of the same station SHALL replace the binding as `conveyor-session-routing` states.

#### Scenario: The fire comment is a binding

- **WHEN** a session is started for the implement station
- **THEN** the issue's one record of that fire carries the session id, the link, the station and the start time

#### Scenario: A later workflow run reads it

- **WHEN** a command arrives hours later on a different runner
- **THEN** the binding is read from the issue and nothing else is needed to address the session
