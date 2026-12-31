## Why

A person watching a run in the console sees a spinner and an elapsed time. Every agent harness shows its reasoning and tool use as it happens, and the runtimes already observe those events and discard them.

## What Changes

- **Run trace.** A runtime may stream what the run is doing: thinking, text, and each tool call with its arguments and output.
- **Pass-through delivery.** The manager forwards the trace to subscribers and stores none of it.
- **Opt-in subscription.** A channel adapter receives the trace only by subscribing. The console is the one adapter that does.
- **Console display, the way pi does it.** The trace stays inline in the transcript, in order, under the run that produced it.
- **Viewer settings.** `full` (default), `tools` or `off`, plus hide thinking. Both are saved in the browser and filter the view only.
- **Browser-only history.** A reload or a late open starts from the next event.
- **All five runtimes** emit what their vendor exposes and omit the rest.
- **Contracts.** The runtime and channel adapter specifications each gain an optional capability. The ban on reporting tool input and output (`API-8`) is scoped to the run report.

No CRD field, chart value or persisted state is added.

## Capabilities

### New Capabilities
- `runtime-trace`: the trace events, what a runtime and the manager owe each other, and who may subscribe.
- `console-run-trace`: how the console shows a live trace and what the viewer controls.

### Modified Capabilities
- `runtime-contract`: the specification states the optional trace.
- `channel-adapter-contract`: the specification states the optional trace subscription.

## Impact

**Code**

| Area | Change |
|---|---|
| `runtimes/{pi,claude,claude-cli,ollama,copilot}` | emit trace events |
| `lib/workclient` | the trace post for Go runtimes |
| `platform/manager` | `POST /work/trace`, `GET /channel/trace/stream`, the in-memory fan-out |
| `platform/console` | backend subscription and relay, the conversations module UI |

**Security.** Tool arguments and output, including any secret in them, reach everyone who can open the console. No server-side setting stops it.

**Reference docs made untrue**

- `docs/contracts/runtime.md` and `docs/contracts/channel-adapter.md` (each needs explicit approval before it is edited)
- `docs/contracts/actions.md`, `docs/contracts.md`
- `docs/console.md`, `docs/security.md`, `docs/concepts.md`, `docs/CHANGELOG.md`

**Adopter site**

- `docs/console-guide.md`, the `docs/runtimes/*.md` pages
- `docs/index.md`, `docs/introduction.md`, `docs/getting-started.md`: checked for claims about what the console shows
- The console screenshots and the landing recording
