## Purpose

The live stream of what a run is doing, from the runtime through the manager to subscribed channel adapters, without being stored anywhere on the way.

## ADDED Requirements

### Requirement: The trace has a vendor-neutral vocabulary
A trace event SHALL be one of `thinking`, `text`, `tool.start`, `tool.update` or `tool.end`. Each SHALL name its conversation and run and carry a sequence number unique and increasing within the run.

Tool events SHALL carry a tool call id. `tool.start` SHALL name the tool and its arguments. `tool.end` SHALL state success or failure.

#### Scenario: Parallel tool calls stay paired
- **WHEN** a run starts two tool calls before either ends
- **THEN** each update and end names the call it belongs to

### Requirement: The trace is optional and omits what it cannot know
A runtime MAY emit no trace and remain conformant. A runtime that emits one SHALL omit any event kind its vendor does not expose and SHALL NOT synthesize it.

Tracing SHALL NOT change the model, its thinking configuration, the tool allowlist, the reply or the run report.

#### Scenario: A vendor without reasoning events
- **WHEN** the vendor exposes no reasoning
- **THEN** the trace carries text and tool events and no `thinking` event

### Requirement: Tracing never affects the run
A runtime SHALL send the trace without waiting on delivery. A failed or refused send SHALL NOT fail, delay or retry the run, and a refusal such as `404` SHALL end sending for that run.

#### Scenario: The manager does not serve the trace
- **WHEN** a trace post answers `404`
- **THEN** the runtime sends no more for that run and the run completes normally

### Requirement: Trace content is bounded
Batches, tool arguments and tool output SHALL be bounded. Content that was cut SHALL be marked as truncated.

#### Scenario: A large tool output
- **WHEN** a tool returns more than the bound
- **THEN** the event carries the bounded part and says it was truncated

### Requirement: The manager passes the trace through and keeps nothing
The manager SHALL forward events only for a conversation's inflight run. It SHALL NOT persist, replay or log trace content, and SHALL NOT record it as activity. A slow subscriber SHALL lose events rather than slow the runtime.

#### Scenario: A late subscriber
- **WHEN** an adapter subscribes while a run is in progress
- **THEN** it receives only events sent after it subscribed

#### Scenario: A post for a finished run
- **WHEN** events arrive for a run that is not inflight
- **THEN** they are discarded

### Requirement: A subscription reaches only what the adapter may already read
The trace stream SHALL require adapter authentication. An adapter with state access SHALL receive every conversation's trace. Any other adapter SHALL receive traces only of conversations bound to its channels and of the members they caused. An adapter that does not subscribe SHALL receive none.

#### Scenario: A chat adapter stays output only
- **WHEN** an adapter never subscribes
- **THEN** no trace reaches it and its thread is unchanged

#### Scenario: A coordinator member is visible
- **WHEN** a member of a bound root conversation runs
- **THEN** the root's subscriber receives the member's trace
