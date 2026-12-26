## 1. Prerequisites and inventory, before any code moves

- [x] 1.1 Merge #537 and the four manager dependency bumps (#362, #313, #315, #361) into this branch as they land. The owner overrode the start gate on 2026-12-25: the branch opens before them, and section 10 (`conversations`) is written only after #537's record is on the branch. Verify: superseded by the override, so the branch holds #537's work and `gh pr list --state merged` shows none of the five. RESOLVED BY THE OVERRIDE: #537 is implemented on this branch (its §1–7), not merged as a separate PR. The four bumps remain open dependabot PRs, deferred to separate PRs rebased onto the modular structure — merging major k8s/controller-runtime bumps into this refactor is out of scope.
- [x] 1.2 Inventory the handlers #540 section 5 already wrote: every command, query and binding, and the package each sits in. Verify: the inventory is written in `design.md` D3, and each module section names the handlers it moves.
- [x] 1.3 Record the baseline run: unit, envtest, conformance and the system pack, with test counts and coverage per package. Verify: the results are committed as `openspec/changes/manager-modulith/baseline-run.md`.
- [x] 1.4 Extract the manager's call graph between today's packages and count calls across each of design D3's proposed boundaries. Verify: the counts are written in `design.md` D3.
- [x] 1.5 Settle the three doubtful boundaries, whether `activity` is foundation, and where `iconfetch` and `iconsync` go, using the counts. Verify: `design.md` D3 and D6 hold the final tables with no row marked first cut.
- [x] 1.6 Add a module column to `docs/contracts/actions.md` for every route, reconciler, sweep and timer. Verify: the table's own test fails on a row with no module.
- [x] 1.7 Spike the record types and per-kind layouts leaving `internal/state` for one kind, on both backends. Verify: the state conformance suite passes for that kind, and the answer is written in `design.md` D6.
- [x] 1.8 Measure every function and non-test file against the 100 and 600 line limits. Verify: the count of each over the limit and the final limits are written in `design.md` D11.

## 2. The guard — deployment-engineer

- [x] 2.1 Write `platform/manager/layering.json` from the final D3 table: modules, layers, kernel, foundation and allowed edges. Verify: a schema test rejects an unknown layer and a package listed twice.
- [x] 2.2 Write the import check under `.github/scripts/`, reading `go list -json` and the table. Verify: its tests under `.github/tests/` cover an upward import, a cross-module import, an unlisted package and a clean tree.
- [x] 2.3 Add the baseline to the import check, where a new violation fails and a stale entry fails. Verify: tests cover both, and the check passes on today's tree with the generated baseline.
- [x] 2.4 Write the size check for functions and non-test files, with the same baseline rules. Verify: its tests cover a function over the limit, a file over the limit and a generated file.
- [x] 2.5 Add `platform/manager/Makefile` with `test`, `lint` and `layers` targets. Verify: each target runs from a clean clone inside the Go container against this worktree.
- [x] 2.6 Add the import check and the size check to `ci.yml` and to `ci-green`'s `needs:`, filtered to the manager and the checks' own files. The Go gate already reports through `ci-green`. Verify: the `ci-discover` test covers the filter, and a pull request touching only `docs/` skips both.
- [x] 2.7 Point `make lint` at the existing Go gate (`.golangci.yml`, the added-lines ratchet). Verify: `make lint` exits 0 in this worktree.

## 3. The rules for every author — deployment-engineer

- [x] 3.1 Write `.claude/rules/layering.md`, path-scoped to `platform/manager/**`, with its table generated from `layering.json`. Verify: a test fails when the printed table and the data differ, and `rules_compliance.py` reports nothing.
- [x] 3.2 Write the three skills in `.claude/skills/`, adapted from `ardanlabs/service`: layer types, module contracts and branching. Verify: each names the state record and the CRD type as the storage edge, and none names a SQL row.
- [x] 3.3 Name the rule, the skills and the `make` targets in `backend-developer` and in the fixer's prompt. Verify: a grep finds each name in both.
- [x] 3.4 Route the layering rule to the readers of `platform/manager/**`. Verify: the review's routing test selects it for a manager path and not for a `signals/` path.
- [x] 3.5 Hand `review-coordinator` each changed manager file's module and layer, and add the boundary lens to its definition. Verify: the review's test suite covers a rule written inside a trigger and an import the check already failed.
- [x] 3.6 Add the scoped rule's row to the table in `CLAUDE.md`. Verify: the row names `layering.md` and its paths.

## 4. Foundation and kernel — backend-developer

- [x] 4.1 Create `internal/kernel` with identifiers, `Namespaces` and the error vocabulary. Verify: it imports only the standard library and the library's core.
- [x] 4.2 Move `namespace`, `metrics`, `control-plane`, `cachescope` and the generic half of `state` with its backends under `internal/foundation`. Verify: only import paths and the `namespace`→`kernel` package/type rename change, and every test passes.
- [x] 4.3 Add a foundation package for the HTTP mux, auth and the leader proxy, taken from `httpapi/server.go`. Verify: `TestActivityProxiesToLeaderWhenReachable` passes unchanged, and `TestChannelOpsStreamADeadConnectionStrandsNothing` confirms `/channel/ops` answers from any replica. (`TestChannelOpsProxiesToLeaderWhenReachable` was retired by async-command-bus — `/channel/ops` no longer proxies to the leader.)
- [x] 4.4 Add the module start test harness: compose one module with the memory bus and its own state. Verify: the harness runs with a stub module, and a call to an absent module returns a refusal.

## 5. Module `wiring` — backend-developer

- [x] 5.1 Write `wiring/contract` and prove every type survives an encode and decode. Verify: the round-trip test covers every exported contract type.
- [x] 5.2 Move the domain rules from `addressing`, `configschema`, `capability_validate.go` and `expectedrefs.go` into `wiring/domain`. Verify: `addressing` and `configschema` move whole with tests unchanged. `capability` and `expectedrefs` keep only the pure rule in `domain`, which imports no CRD or corev1 type. Their CRD-to-plain mapper stays at the controller edge, and the reference-check adapter lives in `wiring/handler`.
- [x] 5.3 Move the module's existing handlers and bindings into `wiring/handler` and its triggers into `wiring/trigger`, splitting any rule a handler holds into `wiring/domain`. The Coordinator reconciler belongs to `coordination` (section 8). Wiring's reconcilers are Pipeline and AgentCapability. Verify: the action table's recorded responses are unchanged and each moved reconciler's envtest passes.
- [x] 5.4 Add `wiring/module.go` and compose it in `cmd/manager`. Verify: the module start test passes for `wiring`, and its baseline entries are gone.

## 6. Module `signals` — backend-developer

- [x] 6.1 Write `signals/contract` and its round-trip test. Verify: the test covers every exported contract type.
- [x] 6.2 Move `ingest` and the rules of `signalroute` into `signals/domain`, and the signal, cooldown and receipt record types into `signals/store`. Verify: the cooldown and routing tests pass, and the state conformance suite passes for the three collections.
- [x] 6.3 Move the existing handlers for `/signal/*`, the `in.signal` consumer, the signal release and the two reconcilers into `signals/handler`, and their triggers into `signals/trigger`. Split any rule a handler holds into `signals/domain`. Verify: the recorded responses are unchanged and each envtest passes.
- [x] 6.4 Replace every read of another module's state with that module's query. Verify: the import check reports no cross-module edge from `signals`.
- [x] 6.5 Add `signals/module.go` and compose it. Verify: the module start test passes for `signals`, and its baseline entries are gone.

## 7. Module `channels` — backend-developer

- [x] 7.1 Write `channels/contract` and its round-trip test. Verify: the test covers every exported contract type.
- [x] 7.2 Split the chat delivery files (`ops.go`, `fanout.go`, `handover.go`, `delivery.go`, `message.go`, `moves.go`, `provider.go`, `token.go`, `vocabulary.go`) into `channels/domain` and `channels/handler`. `router.go` is origination and belongs to conversations (§10). `coordinate.go` belongs to coordination (§8). Neither moves here. Verify: no function exceeds the size limit and the chat delivery tests pass.
- [x] 7.3 Move the existing handlers for `/channel/*` and the two reconcilers into `channels/handler`, and their triggers into `channels/trigger`. Split any rule a handler holds into `channels/domain`. Verify: the recorded responses are unchanged, and `TestChannelOpsStreamADeadConnectionStrandsNothing` passes.
- [x] 7.4 Keep `FanOutThread` the one fan-out point, as one handler. Verify: a grep finds one enqueue path to `out.<channel>`.
- [x] 7.5 Add `channels/module.go` and compose it. Verify: the module start test passes for `channels`, and its baseline entries are gone.

## 8. Module `coordination` — backend-developer

- [x] 8.1 Write `coordination/contract` and its round-trip test. Verify: the test covers every exported contract type.
- [x] 8.2 Move the rules of `chat/coordinate.go` into `coordination/domain`, including the cycle walk and the per-level budgets. Verify: the coordination tests pass. The moved tests keep their assertions. Error-sentinel comparisons become `errors.Is` for lint, and a few tests are renamed to the new surface (`Authenticate`, `CodeFor`).
- [x] 8.3 Move the existing handlers for `/coordinate/*` and the coordinator reconciler into `coordination/handler`, and their triggers into `coordination/trigger`. Verify: the recorded responses are unchanged, and the scope check still runs before any cascade is enqueued.
- [x] 8.4 Add `coordination/module.go` and compose it. Verify: the module start test passes for `coordination`, and its baseline entries are gone.

## 9. Module `runtimes` — backend-developer

- [x] 9.1 Write `runtimes/contract` with the pod request as plain data, and its round-trip test. Verify: the contract names no `ConversationRecord` and no CRD type.
- [x] 9.2 Move the pure rules of `runtimepod` (workspace validation, persistence and continuity rules) and `mcpcompile`'s pure naming rule into `runtimes/domain`. The pod builder (`runtimepod` constructs `corev1.Pod`) and `mcpcompile` (imports `corev1.EnvVar` and the `MCPConfig` CRD) move to `runtimes/handler`, which may import Kubernetes. `PodName`, the `Label*` and the shared volume/claim names move to `kernel` (D3). The runtime start, mediation, drain and workspace validation handlers move to `runtimes/handler`. Verify: the pod builder's fixtures produce byte-identical pods, and the `BuildPod` query answers the builder's pod byte-for-byte.
- [x] 9.3 Add `runtimes/module.go` and compose it. Verify: the module start test passes for `runtimes`, and its baseline entries are gone.

## 10. Module `conversations` — backend-developer

- [x] 10.1 Write `conversations/contract` and its round-trip test. Verify: the test covers every exported contract type.
- [x] 10.2 Keep the conversation/run/blob records in `foundation/state` as a shared storage schema (D6, owner decision). Move `dispatch`, `conversationtask` and `namewords` into `conversations/handler` (they take the record, which handler may import from foundation), and `storagebreaker` into `conversations/domain` (pure). The module is composed with the foundation `Conversations`/`Runs`/`Blobs` handles. Verify: the dispatch fixtures pass unchanged and the state conformance suite passes.
- [x] 10.3 Split the registered reconcile handler into domain functions. The `Reconcile` trigger is already a thin `Send` (#540). Verify: no function exceeds the size limit and the conversation envtest suite passes unchanged.
- [x] 10.4 Move the existing handlers for `/work`, `/work/done`, `/work/context` and the conversation verbs (`internal/conversationtask` and the `httpapi` bindings) into `conversations/handler`, and their triggers into `conversations/trigger`. Verify: the recorded responses are unchanged, including a corrective input from `/work/done`.
- [x] 10.5 Move the admission gate, the slots and the two pools into the module. Verify: the capacity tests pass unchanged.
- [x] 10.6 Move the orphan sweep and the remaining sweeps and timers, already commands behind their triggers (#540), into the module. Verify: each sweep's tests pass unchanged.
- [x] 10.7 Add `conversations/module.go` and compose it. Verify: the module start test passes for `conversations`, and its baseline entries are gone.

## 11. The composition and the old packages — backend-developer

- [x] 11.1 Reduce `cmd/manager/main.go` to configuration, foundation and the module entries. Verify: `main()` is under the function limit and `main_test.go` passes.
- [x] 11.2 Delete `internal/httpapi`, `internal/controller` and `internal/chat`. Verify: the directories do not exist and the manager builds.
- [x] 11.3 Empty the baselines, then delete the baseline files and the code that reads them. Verify: the import and size checks pass, and their tests show no baseline option.
- [x] 11.4 Have another role agent cross-review each module section before the pull request opens. Verify: each section's review is recorded in `cross-review.md`.

## 12. Unit tests — testing-specialist

- [x] 12.1 Run `make test`, `make lint` and `make layers` in `platform/manager`, inside the Go container against this worktree. Verify: exit 0 for each.
- [x] 12.2 Run the manager's envtest suite with `KUBEBUILDER_ASSETS`. Verify: exit 0, and the test count is not lower than in `baseline-run.md`.
- [x] 12.3 Run the conformance tier and the state and bus conformance suites on both backends. Verify: the results match `baseline-run.md`.
- [x] 12.4 Run `go test -race` over the manager. Verify: no race is reported.
- [x] 12.5 Compare coverage per moved package with `baseline-run.md`, using `-coverpkg=./...`. Verify: no package's coverage is lower, or the drop is explained in the pull request.
- [x] 12.6 Run the module start test for every module and the contract round-trip tests. Verify: every module starts alone and every contract type round-trips.
- [x] 12.7 Run `.github/tests/run.sh` for the check scripts and the review's test suite. Verify: exit 0.
- [x] 12.8 List every test whose assertions changed, with the reason. Verify: the list is in the pull request, and it is empty or each entry is justified.

## 13. System tests

- [x] 13.1 Run the full system pack against an image built from this worktree. Verify: every lane that passed in `baseline-run.md` passes, and the result is recorded.
- [x] 13.2 Extend the lane #540 adds, which compares a command family's response on a real cluster with the recorded one, to every family moved here. Verify: the lane passes.
- [x] 13.3 Run the pack's rollout from the previous released manager image to this one and back. Verify: conversations in flight survive both directions and the older image reads every record.
- [x] 13.4 Run the multi-replica lanes, since reconcilers and the leader proxy moved. Verify: `TestEveryWiredFlowIsAllowed` and the leader-proxy lanes pass.

## 14. Documentation

- [x] 14.1 Reference docs: update `docs/testing.md` for the three structural checks and the module start test, and `CONTRIBUTING.md` for the layering section and the `make` targets. Verify: `docs-generate.py --check` passes.
- [x] 14.2 Reference docs: check `docs/concepts.md`, `docs/contracts.md` and `docs/contracts/*` for any internal package name, and record the pages that needed no change. Verify: the list exists and a grep finds no deleted package path.
- [x] 14.3 Rewrite the `platform/manager/` table in `.claude/rules/structure.md`, and reword the state-store door row in `invariants.md`. Verify: a grep finds no path under `internal/httpapi`, `internal/controller` or `internal/chat` in `.claude/rules/`.
- [x] 14.4 Update every `gotchas.md` and `invariants.md` row that names a moved file or test. Verify: every path and test name those rows cite exists.
- [x] 14.5 Add the `docs/CHANGELOG.md` entry under `[Unreleased]`, stating that no upgrade step is needed. Verify: it names the modules and the three checks.
- [x] 14.6 Adopter site: check the landing page, `introduction.md`, `getting-started.md`, `installation.md` and `docs/guides/*`, and confirm `README.md` names no internal package. Verify: the list of pages checked exists.
- [x] 14.7 Run `publication-guard.py --counts` and `retired-vocabulary-guard.py --counts`. Verify: both report 0.
