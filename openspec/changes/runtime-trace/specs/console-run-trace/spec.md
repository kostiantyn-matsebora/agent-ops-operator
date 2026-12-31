## Purpose

How the console shows a run's reasoning and tool use as it happens, the way an agent harness does, and what a viewer controls.

## ADDED Requirements

### Requirement: The trace renders inline and stays
The conversation transcript SHALL show a run's thinking, text and tool calls in the order they happened. They SHALL remain after the reply lands, without folding. When the reply arrives it SHALL replace the run's streamed final text rather than repeat it.

#### Scenario: A run completes
- **WHEN** the reply lands after two tool calls and their thinking
- **THEN** the thinking and both calls stay above the reply, and the answer appears once

### Requirement: A tool call shows its state
A tool call SHALL show its name, arguments and a running, succeeded or failed state. Output SHALL appear as it arrives. Long output SHALL be collapsed to a preview that can be expanded, and truncated content SHALL say so.

#### Scenario: A failing call
- **WHEN** a tool call ends in failure
- **THEN** it is marked failed and its output is shown

### Requirement: The viewer chooses what is shown
The console SHALL offer the levels `full`, `tools` and `off`, with `full` the default, and a separate control hiding thinking. Both SHALL be saved in the viewer's browser and SHALL only filter the view. A change SHALL apply at once, to earlier events too.

#### Scenario: Switching back
- **WHEN** a viewer switches to `off` during a run and back to `full`
- **THEN** every event received meanwhile is shown

#### Scenario: Hidden thinking
- **WHEN** thinking is hidden
- **THEN** each thinking block shows as a collapsed label and nothing is discarded

### Requirement: Trace history lives only in the browser tab
The console SHALL keep the trace in the tab's memory only, bounded, discarding the oldest runs first. The console backend SHALL relay it without storing it. A reload SHALL start from the next event.

#### Scenario: Reload mid-run
- **WHEN** the viewer reloads during a run
- **THEN** earlier trace events are gone and later ones appear

### Requirement: An incomplete trace says so
Where events of a run are missing, the console SHALL mark the gap. A runtime that emits no trace SHALL leave the run shown as before this capability.

#### Scenario: Dropped events
- **WHEN** a sequence number is skipped
- **THEN** the trace marks that part as missing
