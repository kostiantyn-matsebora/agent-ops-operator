## 1. Inventory and spikes before any code

- [x] 1.1 Write `docs/contracts/actions.md`: every route, reconciler, sweep and timer, with its kind, trigger, auth domain and response today. Verify: a test fails when a served route or registered reconciler is missing from it.
- [x] 1.2 Spike a shared Go module in this repository: a tag with a `lib/<name>/` prefix, required from a component whose image builds from its own directory, with a `go.work` for local work. Verify: a throwaway Dockerfile build of one component resolves the module, and the answer is written in `design.md` D2.
- [x] 1.3 List every other Go component's actions and the commands and queries it sends to the manager. Verify: the list is written in `design.md` D8, and each component is named in task 6.1.
- [x] 1.4 Decide with the user whether the library includes the client side, and whether the processors take middleware. Verify: `design.md` D8 and the open questions are updated.
- [x] 1.5 Settle the package names and the call shape, given that Go has no generic methods. Verify: `design.md` shows the final shape.

## 2. The seven modules, with the async machinery moved in unchanged

- [x] 2.1 Create the library as five modules — `lib/cqrs`, `lib/cqrs-command`, `lib/cqrs-query`, `lib/cqrs-http` (stdlib-only) and `lib/cqrs-command-nats` (the NATS extension) — and add `lib/` to `.github/components.sh` as modules that are not images (all seven, with `cqrs-test` and `cqrs-ctrlruntime` from 2.7/2.8). Verify: `components.sh modules` lists all seven, `components.sh images` lists none, and the four stdlib modules' dependency lists are empty.
- [x] 2.2 Move the async machinery (task model, consumer pool, memory transport, conformance suite, entrylog, hand-over contract) into `cqrs-command`, the Watermill publisher/subscriber/convoy controller/records into `cqrs-command-nats`, and the shared contracts into `cqrs`. Verify: no behaviour change (imports plus identifier renames only), and every test in every module passes.
- [x] 2.3 Point the manager at the library. Verify: the manager builds and its full suite passes, including envtest.
- [x] 2.4 Run the conformance suite on the memory and NATS transports, and the three-node cluster test, from the library. Verify: the results match the results before the move.
- [x] 2.5 Define the base contracts in `cqrs` (Command, Query, Meta, PageRequest, QueryResponse, Error, ErrorCode) and the Execution handle in `cqrs-command`. Verify: unit tests build each contract, a command carries its command id, key and correlation id, a query response with both data and an error is refused, a page request carries a limit and an offset, and an error code outside the closed set of eight is refused.
- [x] 2.6 Release the seven modules with tags and make the manager require those versions. Verify: an image build of the manager resolves them with no `go.work`.
- [x] 2.7 Build `lib/cqrs-test` (package `cqrstest`): a wired harness — command processor over the in-memory transport, query processor, middleware, registration helpers, and a magic method that runs a handler on the payload and returns the result. A handler test is mode-agnostic: create the command/query, call one method, assert the result (design D15). Async, convoy and generic behaviour are tested once in the framework, not per command.
- [x] 2.8 Build `lib/cqrs-ctrlruntime` (package `ctrlruntime`): the controller-runtime binding registering reconcile handlers on the command processor, with unit tests. Verify: `go test ./...` passes and statement coverage meets the quality gate floor.

## 3. The Send and Post contracts

- [x] 3.1 Add the CommandProcessor registry holding a command type's handler and async delivery policy, and the `Send`/`Post` contracts. Verify: a unit test registers a command, sends it with `Send` and posts it with `Post`, and each is delivered its own way.
- [x] 3.2 Add `Send`: run the handler in the calling process and return its typed result or refusal. Verify: tests for the result, the refusal, a run with the async transport stopped, and a command sent twice with the same id, whose handler runs twice.
- [x] 3.3 Add `Post`: durably submit and return an Execution handle carrying the execution identifier. Verify: a test posts a command and reads its status back by the id, and a test shows the mode is the contract called — no mode argument and no registration flag changes it.
- [x] 3.4 Prove the asynchronous delivery is unchanged. Verify: the existing convoy and hand-over tests and the conformance suite pass without edits.

## 4. The query processor

- [x] 4.1 Add the query registry and `Execute` in `cqrs-query`. Verify: a unit test registers a query and gets its data.
- [x] 4.2 Make `cqrs-query` independent of `cqrs-command`. Verify: a module-graph check (`go list`) fails if `cqrs-query` gains a dependency on `cqrs-command`.
- [x] 4.3 Verify a query leaves no task. Verify: a test executes a query and finds nothing on the async transport.

## 5. The HTTP transport and the manager's routes

- [x] 5.1 Build `cqrs-http`: the inbound transport that decodes a request, calls the processor (`Send`/`Post`/`Execute`), encodes the response, maps a refusal code to an HTTP status, and answers an async command 202 with a Location link. Routes declare wire-shape-preserving bindings. Verify: unit tests serve a sync command, an async command (202+Location) and a query, each with its declared shape, and a refusal maps to the right status.
- [x] 5.2 Add the execution-status tracking endpoint to `cqrs-http` (a query over the task log). Verify: a posted command's status is readable by its execution id.
- [x] 5.3 Move one sync command end to end onto a binding to prove the shape. Verify: its recorded response from 1.1 is unchanged.
- [x] 5.4 Move the sync small writes: channel and signal state and status, mark read, `POST /activity`. Verify: the recorded responses are unchanged and they run with the async transport stopped.
- [x] 5.5 Move the already-async commands to `Post` bindings: `/command/conversations/{name}/reopen|delete|reset-context`, `POST /signal/inbound`, and the retired `POST /channel/inbound` (410 replacement). Verify: the recorded responses are unchanged, and each answers 202 with a status link.
- [x] 5.6 Move the coordinator and runtime commands: `invoke`, close, escalate, `/work/done`, `/work/context`. Verify: the recorded responses are unchanged, including a corrective input from `/work/done`.
- [x] 5.7 Move the queries onto bindings and name each one's read model or source of truth in the action table. Verify: the action table test fails on a query with neither.
- [x] 5.8 Remove `acceptAndEnqueue` and the per-endpoint accept code. Verify: a grep finds neither.
- [x] 5.9 Move `GET /work` and the ack and done ends of `/channel/ops` to commands, keeping the long poll in the HTTP trigger. Verify: the recorded responses are unchanged and a poll still waits up to 30 seconds.
- [x] 5.10 Move the sweeps and timers to commands behind their triggers. Verify: each sweep's tests pass unchanged.
- [x] 5.11 Move the nine reconcilers to commands behind their `Reconcile`, one kind at a time, with the requeue mapped from the result and leader election still gating the trigger. Verify: each reconciler's envtest passes unchanged and a non-leader sends no command.
- [x] 5.12 Add the streaming-query contract to `cqrs-query` (`RegisterStream`/`ExecuteStream`, a handler opening a feed) and the generic SSE binding to `cqrs-http` (headers + flush, resync-on-open-error, keep-alive, pump, resync-on-close), generalizing the manager's `streamSSE` (design D17). Verify: unit tests serve a feed, a resync on a stale cursor, and a keep-alive.
- [x] 5.13 Convert the five SSE streams to streaming-query bindings: `/activity/stream`, `/state/conversations/stream`, `/state/signals/stream`, `/state/tasks/stream`, `/channel/ops/stream`. Verify: the recorded framing, resync and keep-alive are unchanged and the leader-proxy fallback still serves a non-leader's own buffer.

## 6. The other components

- [x] 6.1 For each Go component — signals/cron, signals/alertmanager, signals/k8s-events, signals/ha, signals/pulse, signals/telegram, channels/telegram, gateways/telegram, platform/console, platform/context-sync, platform/egress-proxy, platform/housekeeping, platform/mcp-aops, platform/mcp-pulse, platform/workspace-sync, runtimes/ollama — route its own actions through the library, and replace its hand-written `manager.go` with the library's sender where it has one (the six signal adapters, channels/telegram, platform/console). Verify: each component's own tests pass and its image still builds from its own directory.
- [x] 6.2 Add a check that fails when a Go module listed by `.github/components.sh modules` does not use the library. Verify: the check passes on the repo and fails on a module that drops the import.

- [x] 6.3 Add a check that fails when a component imports another component's `internal` package. Verify: it passes on the repo and fails on a test import of one.

## 7. Unit tests

- [x] 7.1 Run `go build ./... && go vet ./... && go test ./...` in every module touched, the library's seven and every adopting component. Verify: exit 0 in each.
- [x] 7.2 Run the manager's envtest suite with `KUBEBUILDER_ASSETS`. Verify: exit 0.
- [x] 7.3 Run `go test -race` over the library, `internal/httpapi/...` and `internal/controller/...`. Verify: no race reported by this change.
- [x] 7.4 Check that a stdlib-only component still lists no third-party dependency. Verify: its `go.mod` has no `require` of a third-party module.

## 8. System tests

- [x] 8.1 A lane that stops the bus, asserts a sync command still returns its result and an async one refuses. Verify: the lane passes in `platform/manager/test/system/`.
- [x] 8.2 A lane that runs every moved command family against a real cluster and compares each response with the recorded one. Verify: the lane passes.
- [x] 8.3 Build every adopting component's image from its own directory. Verify: every image builds, and `.github/components.sh images` is unchanged by `lib/`.
- [x] 8.4 Run the pack and the dispatched `system-smoke.yml`. Verify: both green, result recorded.
  - Result: `system-smoke.yml` run 51453528768 SUCCESS. The local full pack
    (`SYSTEM_TIER=full`) ran 53 PASS / 5 FAIL / 3 SKIP. Three failures were this
    change's own and are fixed: the bus-stop lane read `/status` (state store)
    instead of a Kubernetes-backed read, and housekeeping / pi-shaped-runtime-pod
    were k3d image-import flakes that pass on re-import. The remaining two
    member-pool lanes (`TestNestedCoordinatorChainLongerThanTheMembersCeilingCompletes`,
    `TestFullConversationsPoolStillAdmitsMembersUpToTheirOwnCeiling`) fail
    identically with an `origin/master` manager on this slow single node —
    pre-existing timing fragility, not a regression, tracked in #624.
    `system-full.yml` gates nothing while it is tuned.

## 9. Documentation

- [x] 9.1 Update the reference docs named in the proposal's Impact: `contracts.md`, `concepts.md`, `testing.md`. Verify: `docs-generate.py --check` passes and a grep finds no claim that an endpoint carries its own accept code.
- [x] 9.2 Update `.claude/rules/structure.md` for the `lib/` group and the module rule, and `invariants.md` for the converted-verb row. Verify: a grep finds no stale claim.
- [x] 9.3 Add the `docs/CHANGELOG.md` entry under `[Unreleased]`. Verify: it names the library, the sync mode and each family moved.
- [x] 9.4 Adopter site: check `introduction.md`, `getting-started.md`, `installation.md` and `docs/guides/*`, and record the pages that needed no change. Verify: the list exists.
- [x] 9.5 Add `acceptAndEnqueue` to `.github/retired-vocabulary.json` with its replacement, the command processor. Verify: `retired-vocabulary-guard.py --counts` reports 0 and a grep finds no current claim of it.
- [x] 9.6 Run `publication-guard.py --counts` and `retired-vocabulary-guard.py --counts`. Verify: both 0.
