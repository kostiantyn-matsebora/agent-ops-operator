## Why

The manager already has the asynchronous half of a command processor. It is the `Bus` (#532): a command is submitted, delivered by a convoy queue, and handled with retry and task records. It runs on Watermill.

It has no synchronous half, and nothing for queries. So the HTTP layer mixes reading and writing in one handler. A reader cannot tell a command from a query.

`handleWorkDone` reads the record, judges a Coordinator turn, records the run, clears the inflight run and moves the phase. `tryDispatch` reads, decides and writes. Each endpoint carries its own accept-and-run-later code (`acceptAndEnqueue`).

The unit is the **action**. An action is a command or a query whatever triggers it: an HTTP route, a reconcile loop, a sweep, a timer, a queue message. The trigger only builds the request and calls a processor.

Brighter and Darker in .NET have this shape: a command processor with sync and async, and a query processor. Go has no equivalent. Watermill's command bus covers only the asynchronous part, and has no query side.

## What Changes

- **The command processor gets two contracts.** `Send` runs a command's handler in-process and returns its typed result. `Post` durably submits it and returns an execution handle to track. The caller chooses the mode by which contract it calls. Registration carries the handler and the async delivery policy, not a mode flag. The asynchronous delivery is **unchanged**.
- **A query processor.** It is separate. `Execute` runs a query's handler and returns data. It changes no state.
- **The library is the application layer, and it defines the message contracts.** Beside the two processors it defines what crosses them: a base command, a base query, and the response of each. Triggers, such as HTTP and reconcile loops, sit outside it. Handlers, which hold the domain logic, sit inside each component.
- **Both are one library**, shared by the components, as seven modules: `cqrs` (contracts, middleware, client), `cqrs-command`, `cqrs-query`, `cqrs-command-nats`, `cqrs-http`, `cqrs-test` and `cqrs-ctrlruntime`. Not part of `platform/manager/internal`.
- **The inbound HTTP transport is shared.** `cqrs-http` serves registered commands and queries over HTTP — decode, call the processor, encode, error→status, `202+Location` for async, and the tracking endpoint. Routes declare wire-shape-preserving bindings. The manager is not the only component that serves commands and queries.
- **The components use it.** The manager's HTTP routes first. Then every other Go component, for its own actions.
- **Every action is a command or a query, whatever triggers it.** The HTTP handler, the reconcile loop, the sweep and the timer each build a request and call a processor. The logic lives in the handler.

Nothing here changes the async delivery's behaviour, and nothing changes a route's wire contract unless the action table (`docs/contracts/actions.md`) says so.

## Out of scope

Mapping the message contracts to a port, such as one uniform HTTP envelope, is a later change. The contracts here are Go types, and the existing routes keep their wire shapes.

## Open questions

The design settles each. None is guessed here.

- **How components consume a shared module.** Settled (D2): tagged modules, a `go.work` for local work, a spike proved the proxy resolves the tags.
- **The client side.** Settled (D8, task 1.4): the library includes the typed sender.
- **The call shape in Go.** Settled (D12): top-level generic functions, `Send`/`Post`/`Execute`.
- **Middleware.** Settled (D11, task 1.4): an ordered chain on both processors.
- **Who decides the mode.** Settled (D4): the caller, by contract.
- **Events.** Whether a command publishes an event. This is not part of this change unless asked for.

## Capabilities

### New Capabilities

- `cqrs-library`: a shared library with a command processor, a synchronous and an asynchronous path, and a separate query processor. It is consumed by the components as a module.
- `action-processing`: every action is a command or a query whatever triggers it, and its trigger only calls a processor.

### Modified Capabilities

- `command-bus`: the command processor exposes two contracts, `Send` (sync) and `Post` (async), beside the unchanged async delivery.

## Impact

| Area | Change |
|---|---|
| New `lib/cqrs`, `lib/cqrs-command`, `lib/cqrs-query`, `lib/cqrs-http`, `lib/cqrs-test` | stdlib-only — the contracts, middleware and client, the command processor with its async machinery, the query processor, the inbound HTTP transport, and the test harness |
| New `lib/cqrs-command-nats` | the NATS and Watermill async extension, moved out of `platform/manager/internal/commandbus`. Only the manager imports it |
| New `lib/cqrs-ctrlruntime` | the controller-runtime binding registering reconcile handlers on the command processor |
| `platform/manager/` | imports the library. HTTP routes become wire-shape-preserving bindings on `cqrs-http`. The nine reconcilers and the sweeps become command handlers behind their triggers |
| Other Go components | every Go component routes its own actions through the library. The first task lists them |
| The message contracts | new types in `cqrs`, reusing `Kind` and `ErrorCode` verbatim. `Queue`, `Key`, `CommandID` live in `cqrs-command`. The spec lists eight codes, adding `unauthorized` to the seven the async machinery had |
| `.github/components.sh` | `lib/` is modules that are not images, like `test/` |
| Module releases | the seven modules need their own versions and tags |
| `docs/` reference | `contracts.md`, `concepts.md`, `testing.md`, `CHANGELOG.md`, and the new `docs/contracts/actions.md` |
| `.claude/rules/` | `structure.md` (the new group), `invariants.md` (the converted-verb row) |
| Adopter site | `introduction.md`, `getting-started.md`, `installation.md` and `docs/guides/*` describe no route. The documentation task checks each and records that |

**Builds on #532, merged.** The `command-bus` spec on master still describes the log engine #532 replaced. That spec change is owed separately.
