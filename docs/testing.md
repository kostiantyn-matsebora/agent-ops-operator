# Testing

agent-ops is verified at four tiers, and each of the first three exists for
what the one below it structurally cannot decide. The fourth is orthogonal to
that chain — see below.

| Tier | Runs | Decides | Cannot decide |
|---|---|---|---|
| **Unit and envtest** | every module's `go test`, and the operator's suite against a real API server | rendering, parsing, scheduling, and what a reconciler writes to a CR | anything the kubelet, the scheduler, a CSI driver or a live authorizer decides — envtest runs none of them |
| **Contract conformance** | every adapter's and runtime's **built binary**, black-box, against a fake manager | that an adapter speaks the adapter contracts — read, acknowledge, report, `contract=`, inbound push, listing, status, no relay loop, a visible-or-error thread-less send, an act-or-error `delete-conversation`, and a retry budget bounded by the delivery TTL for a channel adapter, and normalized emission, bearer auth and a surfaced rejected post for a signal adapter — plus, for a runtime, allowlist composition, `turns[]`/`toolCalls[]` bounds trimming, and the idle-TTL exit | anything about the cluster |
| **System** | the chart from the working tree on a real single-node cluster (k3s under k3d), images built from the same commit | the substrate: credential projection by the kubelet, RBAC as the authorizer enforces it, informer liveness, context continuity across a pod restart, admission FIFO on a real pod DELETE, the signal loop breaker under a runtime that really cannot start, and — for the default `nats` state backend — a server pod loss, and quorum loss, and the import from `kube` racing an old replica | answer *quality* — that is an eval harness, a different project |
| **Console browser e2e** (`e2e-live`, nightly) | Playwright driving a real browser against the full tier's own cluster and console — or any already-running install, by hand | real K8s API behavior none of the three above actually exercises (see below), and what a real browser renders for a real signal through the real console | anything the tiers above already gate — it is read-only verification, never a substitute for them |

The mocked-API browser smoke, `platform/console/ui/shell/e2e/`, gates every console
pull request alongside contract conformance. It runs as the `console-e2e` job
in `ci.yml`.

It uses a real browser but no cluster and no secret, the same gating posture as
contract conformance. The system tier does not gate pull requests.

It is a different suite from `e2e-live` below. A rendering check against a
mocked backend, not a behavior proof against a real one.

| Tier | Required |
|---|---|
| Unit | ALWAYS, every function and error branch a change touches |
| Conformance | WHERE APPLICABLE, behaviour a contract promises to more than one implementation |
| System | ALWAYS ADDRESSED (a section, or one ticked line saying why not), critical paths a cluster decides (`platform/manager/test/system/`) |
| Console browser e2e | OPTIONAL, UI paths in a browser (`e2e-live`) |
| Documentation | ALWAYS, its own last task, reference docs and the adopter site |

A test that cannot fail against the old code proves nothing, so show it
failing first. Skipping a required tier is the user's call, never the
author's, and the pull request says so.

**Every change declares its first and third tiers in its own task list.**
`docs-task` in CI refuses to finish a change missing any of the three — see
`CONTRIBUTING.md`.

An openspec change's `tasks.md` ends with, in order:

1. a unit-test section
2. a system-test section — one ticked line states when nothing a cluster decides was touched
3. a documentation section

## The console's browser tier (`e2e-live`), and why it exists beside the other three

`platform/console/ui/shell/e2e-live/` — 25 Playwright specs, `global-setup.ts` and
`support/` — was added for `chat-shaped-conversations` because unit tests and
envtest both missed a defect only a real API server and a real rendered page,
together, could expose:

- `ThreadBinding.ReadAt` / `ReaderMark.ReadAt` were `*metav1.Time`, which the
  Kubernetes API serializes at SECOND granularity, silently dropping the
  sub-second component the mark-unread rewind needs.
- A freshly-read message could therefore count as unread forever, in
  ordinary, continuous operation.
- `platform/manager/test/system/lifecycle_test.go`'s
  `TestConsoleMarkReadThenUnreadRewind` is this defect's own regression test.
- `internal/integration/channelread_test.go`'s
  `TestChannelReadPreservesSubSecondPrecision` now pins the same round-trip
  in the gating envtest suite.

- **It is a BLACK-BOX reader of the rendered page**, never a second way to
  arrange state — setup goes straight at `kubectl` and the manager's own HTTP
  surface (`support/kube.ts`, `support/manager.ts`), exactly as the Go system
  pack's typed client does, and every assertion reads the console's own
  rendering.
- **It runs NIGHTLY, wired into the full system tier.** `system.yml`'s `full`
  tier job (fired by `system-full.yml`) runs it against the same k3d cluster
  and chart install the pack already stood up for that run — kept alive with
  `SYSTEM_REUSE=1` for that tier only, then torn down once the browser pass
  finishes. It still never gates a pull request: cluster provisioning stays
  reserved for the smoke and full tiers.
- **`test:e2e` is the separate, pre-existing mocked-API rendering smoke** —
  a different config, under `../e2e`, with no real backend. That one gates
  every console pull request (see above), not this suite.
- **Run it by hand against any already-running install** the same way as
  before:

  ```sh
  cd platform/console/ui/shell
  kubectl port-forward svc/agentops-console 18099:8080 &
  npx playwright test --config e2e-live/playwright.config.ts
  ```

  ```powershell
  cd platform/console/ui/shell
  Start-Process kubectl -ArgumentList 'port-forward','svc/agentops-console','18099:8080'
  npx playwright test --config e2e-live/playwright.config.ts
  ```

- **It needs an already-running cluster.** `global-setup.ts` hard-requires
  `kubectl` on PATH against a real context and a reachable manager Service —
  it provisions neither. A plain session that never stood up a cluster has
  nothing to point it at.
- **A cloud session runs it too, once the pack has stood up a cluster.**
  `remote-session.md`'s bootstrap installs `k3d`/`kubectl` and starts docker,
  and the testing station runs every tier — the system pack and this one —
  in the session itself, never dispatched to CI.
- **It owns no cluster lifecycle.** Point it at any already-running install —
  the Go system pack's own cluster (`SYSTEM_REUSE=1`), a local `rancher-desktop`
  deploy, anything reachable — it arranges its own fixtures through
  `global-setup.ts` and tears down only what it opened (a port-forward to the
  manager).

| Variable | Does |
|---|---|
| `E2E_LIVE_CONSOLE_URL` | the console's base URL — default `http://localhost:18099` |
| `E2E_LIVE_KUBE_CONTEXT` | the `kubectl` context to use — default `k3d-agentops-e2e` |
| `E2E_LIVE_NAMESPACE` | the namespace fixtures are created in — default `agent-ops` |
| `E2E_LIVE_KUBECTL` | overrides the `kubectl` binary resolved from an absolute `PATH` entry |

**It runs once per registered look, at the desktop viewport.**
`e2e-live/playwright.config.ts` declares one project per registered look. There
is one today, `workspace`, pinned at 1440 by 900 — the desktop row of `console-looks`'
own viewport table (see below).

`support/test.ts` wraps navigation so every spec's `page.goto` carries the
project's `?look=`, with no per-spec change needed.

`npx playwright test --config e2e-live/playwright.config.ts`, with no
`--project` flag, already runs every one — `system.yml`'s full tier does exactly
that, so a second look registered later is covered with no extra step.

Console-only rendering — which look, which viewport, which motion plays —
needs no new system-pack lane: nothing about it is decided by a kubelet, RBAC
or an informer. The real-cluster-plus-real-browser proof it needs is this
tier, run once per look.

## The testing station: coverage of the lines a change adds

The delivery workflow's testing station (`.github/routines/test-change.md`) is a
session, never a CI job. It runs each tier itself.

It judges the **lines the pull request adds or changes**, per tier: 90 percent for
unit, 70 for system, 50 for e2e. A tier with no changed lines in its domain is not
applicable.

A tier that ran but left no coverage file fails as a collection failure. It never
reads as zero changed lines.

**Every tier runs in the session, the system tier included, and none is dispatched to CI.**
In a cloud sandbox the pack turns `SYSTEM_K3S_OOM_FIX` on, since pods there cannot lower
`oom_score_adj`.

It also finds the host's trust bundle for `SYSTEM_BUILD_CA` by itself, so nothing is set by
hand, and an explicit value still always wins. If it still cannot run, the station stops and
says why.

**Rounds are incremental.** Round 1 runs each tier in full and keeps its coverage profile.
A later round re-runs only the tests that failed and the tests the tester added.

Each later round adds its profiles to the kept ones — a block counts as covered when any
profile covers it. One full run of each tier closes the station, and only that run is judged
passed.

A lane that also fails on the base branch is not the change's work: the report lists it
separately. `testing.excluded_from_tier` in `.github/review-triage.json` names code a tier
cannot reach by construction, such as the state backend conformance harness and the kube
backend for the NATS-backed system pack.

| Tier | Coverage comes from |
|---|---|
| unit | `go test -coverpkg`, vitest, `node --test`, the script suites |
| system | the operator built with `-cover` (`SYSTEM_COVER=1`), written to `system-coverage.out` when the pack ends |
| e2e | the mocked browser suite against a build instrumented by `E2E_COVERAGE=1` (`npm run test:e2e:coverage`). `e2e-live` runs against an uninstrumented console and contributes none |

Where a change alters what the agent is told, which tools it holds, or how its
output is read, the station runs the tests that drive a conversation against a
real runtime.

The path list is `testing.agent_facing_paths` in `.github/review-triage.json`. The
session may add to it and never waive it.

The credential is an environment variable. A workstation or CI holds the vendor's
own name, `CLAUDE_CODE_OAUTH_TOKEN`. A cloud session strips that name, so its
environment stores `AGENTOPS_REAL_MODEL_TOKEN` and the station maps it for the
test process only. With neither, the station stops.

Tests written for the real model assert outcomes, never wording.

## The console's lanes

The console is two containers, so its checks sit at the edges between them as
well as inside each. [The console page](console.md#what-it-is-structurally)
owns the layout.

### The backend and the frontend

| Check | Runs | Decides |
|---|---|---|
| Import check | `python3 .github/scripts/layering-check.py --root platform/console` | an import `platform/console/layering.json` forbids, a package in no entry, an edge between the two adapter components in either direction |
| Module start test | each module's own `go test` | a module composes alone, and a call to a module that was not composed refuses instead of panicking |
| Read-only source | `internal/core` unit test | the Kubernetes source's method set is `Get`, `List` and `Watch`, so a write call does not compile |
| Frontend image | a built `Dockerfile.frontend` run read-only and non-root against a fake backend | the entry-page fallback, `404` for a missing hashed asset, no caching of the entry page, `/healthz` on 8081 and the `/api` proxy |
| Header forwarding | the same run | an identity header reaches the backend with its value, none is invented and `X-Forwarded-Proto` keeps the Ingress's scheme |
| Frontend probe and policy | `TestConsoleFrontendProbesTheHealthPort` and the frontend admission render test | `httpGet /healthz` on the health port, and a policy rule admitting 8081 with no `from` |
| Backend name | `TestAdapterWorkloadName` and the console envtest | the labelled console adapter is `agentops-console-backend` and every other adapter stays `agentops-adapter-<name>` |
| Channel side | `internal/channel` unit tests | each op is acknowledged once, a re-offer is tolerated and nothing is posted through the channel contract |
| Signal side | `internal/signal` unit tests | a new request and a reply, the `409` and `404` replies, and a reply held back until the manager's contract header says `2.7.0` (`COMPAT-7`) |

### The workspace

Run from `platform/console`, the npm workspace root.

| Check | Command | Decides |
|---|---|---|
| Unit | `npm test` | each package's vitest suite |
| Boundary | `ui/shell/src/boundary.test.ts` | the model layer imports no presentation, a look imports no other look and not the API client, the SDK imports no module and no look, and a module imports only the SDK |
| Standalone module build | `npm run check:modules` | each module's UI builds alone, with only the SDK and the peers, and rules a to e hold. A failure names the module and the rule |
| Theme contract | the SDK's and the shell's theme tests | every theme defines every token in both schemes, and resolution skips an unregistered name |
| Module check, colour | `npm run check:modules` | a literal colour or a custom property outside the contract fails and names the file |
| Theme matrix | `ui/shell/e2e/theme-matrix.spec.ts` | every registered module under every registered theme in both schemes, and the four statuses separate in grayscale |

### The console backend as an adapter

The console backend binary is one of the implementations the conformance suite
runs black-box, in the channel set and in the signal set
(`platform/manager/test/conformance/console_backend_test.go`). Four
obligations bite because one process plays both roles.

| Obligation | Test |
|---|---|
| An op the channel side renders never returns as a signal (`ADA-5`) | `TestConsoleBackendNeverReingestsARenderedOpAsASignal` |
| The correlation id is propagated verbatim and never minted (`ADA-14`, `ADP-2`) | `TestConsoleBackendReplyPropagatesTheCorrelationIDVerbatim` |
| No dedup, cooldown or grouping in the adapter (`ADP-3`) | `TestConsoleBackendAppliesNoDedupCooldownOrGrouping` |
| Acknowledge on receipt and never call `/done` | `TestConsoleBackendAcknowledgesOnReceiptAndNeverCallsDone` |

```sh
cd platform/manager
go test -tags conformance -count=1 -v ./test/conformance/ -run Console
```

### The chart

Render tests prove the console's two workloads.

- **Each policy selects exactly its own workload's pods**, and a wrong label
  fails the test naming the policy.
- **`TestEveryWiredFlowIsAllowed`** covers every edge of the console, so a
  removed frontend-to-backend rule fails and names that edge.
- **The backend's Role holds no write verb and no `secrets` access.**
- **`commandToken` in the console `Channel`'s Secret equals the manager's
  command credential**, on a fresh install and on an upgrade, and a cluster-less
  upgrade mints no new value.
- **`classic` is tolerated with a warning, any other unknown look fails**,
  `console.image` is ignored with its replacements named, and an unknown
  `console.defaultTheme` or `console.modules` id fails naming the accepted ones.

### The system lanes

Four lanes in `platform/manager/test/system/console_edges_test.go`. The first
and the last run in the full tier only — the first needs a cluster that
enforces policies, the last is the exhaustive write-verb matrix the smoke
tier only samples (below).

| Lane | Tier | Decides |
|---|---|---|
| `TestConsoleNetworkPoliciesIsolateTheBackendAndKeepTheFrontendOffTheManager` | full | a stray pod cannot reach the backend, the frontend reaches no manager port, and each policy selects the live pods |
| `TestConsoleBackendAccountCannotWriteAndFrontendHoldsNoToken` | smoke, full | `kubectl auth can-i` denies a representative write verb (`delete`) on every resource to the backend's account, and the frontend pod mounts no token |
| `TestConsoleStreamArrivesUnbufferedThroughTheFrontendAndConfirmsATypedMessage` | smoke, full | an event arrives through the frontend as it is written, and a message typed in the console returns to it and confirms the pending bubble |
| `TestConsoleBackendAccountDeniedEveryWriteVerb` | full | every write verb, not only the representative sample, on every resource (#641) |

`e2e-live` runs through the Service `agentops-console`, the frontend, so every
view renders from real data through both containers.

## What gates a pull request

**Contract conformance, and nothing that needs a cluster.** It is a minute of
`go test`, deterministic, with no secret, so it runs for every pull request —
from a fork too — and reports through `ci-green`, the one required check.

**The Go gate gates the same way, inside each module's own job.**

- Every module's job runs the `go-lint` action after `go vet`.
- `golangci-lint` judges only the lines a pull request adds or touches.
- Existing code never blocks a change that did not write it.
- A canary runs once, in the `operator-vet-lint` job only, because the config is shared. It feeds the gate a known piece of spaghetti, a sample of small idiom slips and a forbidden import, so a loosened limit or a dropped linter fails the build.
- `.claude/rules/go.md` owns the rules.

The console's mocked-API browser smoke (`console-e2e`) gates the same way,
for a console pull request only — a real browser, but no cluster either.

**It includes the viewport matrix** (`e2e/viewport-matrix.spec.ts`, under `platform/console/ui/shell`), every
registered look's every page loaded at six named sizes:

| Name | Size | Pointer |
|---|---|---|
| phone | 390 by 844 | touch |
| tablet portrait | 768 by 1024 | touch |
| tablet landscape | 1024 by 768 | touch |
| laptop | 1280 by 800 | mouse |
| desktop | 1440 by 900 | mouse |
| wide | 2560 by 1300 | mouse |

The list lives once in `e2e/support/viewports.ts`, pinned against
`console-looks`' own table so the two cannot drift. At every size, no page
scrolls sideways, every control stays reachable, and on a touch viewport every
control is at least 44 pixels in its smaller dimension.

The cluster smoke — a thin k3s run on the stub runtime — gates a **release**
instead: it runs on the tagged commit before an image or
the chart is published, and on demand against any branch.

**It runs ONCE PER COMMIT, not once per tag** — a release publishes many
independently-versioned artifacts from one commit, so before provisioning a
cluster the release workflow:

- looks up the commit's existing smoke result
- reuses a passed one from any earlier run
- waits — bounded — for one already in flight rather than racing it
- runs its own only where none passed and none is in flight

The full pack, including the lane that drives the real agent runtime with a
real credential, gates nothing:

- it runs nightly when master moved, and on demand
- its lane spends real tokens
- its flakiness must not block work while it is tuned

A fork pull request runs every tier its secret access allows and is not failed
for the rest. Secrets being unavailable to forks is the intended access
boundary, not a limitation to work around.

### The gating tier's wall-clock budget (#641)

**A gate answers "is it broken?" quickly. The exhaustive matrix belongs in
the full tier.** `manager-v0.70.0`'s release smoke took 20m33s against a 20m
budget, measured mostly in three lanes:

| Lane | Measured | Moved |
|---|---|---|
| `TestConsoleBackendAccountCannotWriteAndFrontendHoldsNoToken`'s write-verb sweep | 138s | yes — samples one verb in the gating tier, the full matrix moved to `TestConsoleBackendAccountDeniedEveryWriteVerb` (full tier) |
| `TestReplicasTwoDeliversEveryConsoleThread` | 86s | no — a single regression scenario for a real, once-shipped starvation bug, not a combinatorial matrix. Its cost is scheduling a second replica, not a sweep this page can shrink without losing the scenario |
| `TestWorkspaceAgentFileWithRepoAndWorkingDirResolveThroughARealPod` | 75s | no — one real-pod run proving repo/working-dir disambiguation, already a single concern near the ~1 minute target |

The gating budget (`SYSTEM_BUDGET`) moved from 20m to 18m, reflecting the
write-verb sweep's own saving. Per the #618 precedent it is only ever
lowered.

The manager's own `-tags conformance` suite (`ci.yml`, ~6 minutes measured)
has no comparable exhaustive matrix. Its four lanes over 60s each prove one
documented, real-time behaviour, not a sweep over many inputs, so none
moved:

| Lane | Proves |
|---|---|
| `TestRuntimeOllamaIdleExit`, `TestRuntimePiIdleExit` | the idle-TTL exit, waited out at the finest minute grain the env var allows |
| `TestChannelTelegramConformance` | a retry budget bounded by the delivery TTL, including a window it must stay under |
| `TestSignalK8sEventsConformance` | the k8s-events signal adapter's own conformance set |

**Reusing one release smoke across several tags pushed together is already
solved**, above — the commit-keyed lookup this release workflow already
runs.

## The manager's three structural checks

The manager is six modules in five layers (`.claude/rules/layering.md`).
Three checks hold that shape, and none of them reads a baseline.

| Check | Runs | Fails on |
|---|---|---|
| Import check | `.github/scripts/layering-check.py` | an import the table forbids, a package in no entry, a forbidden prefix in a domain, contract or kernel package |
| Size check | `.github/scripts/size-check.py` | a function over 100 lines or a file over 600, generated and test files exempt |
| Module start test | `platform/manager/test/modtest` and each module's `module_test.go` | a module that cannot compose alone, or a call to an absent module that does not refuse |

- **The table is data.** `platform/manager/layering.json` is the one source. The import check reads it and `go list`, and the rules file's table is generated from it.
- **The size check is cheap.** It reads files and needs no toolchain, so it runs first.
- **The module start test needs no cluster.** `modtest.Host` composes one module over the in-memory bus, with its collections in memory. It drives the module through `Send` and `Ask`.
- **An absent module refuses.** Reaching a module that was not composed fails with the kernel's `Absent`, never a panic and never a nil result.

Run the first two from the repository root, or with `make`:

```sh
make -C platform/manager layers          # the size check, then the import check
make -C platform/manager layers-size
make -C platform/manager layers-imports
```

The module start tests are ordinary `go test`, so `make -C platform/manager test` runs them.

CI runs the first two as the `layering` job, reporting through `ci-green`. The job is skipped when no file the checks read changed.

## The state store conformance suite

The manager reaches conversation state, `Signal`s, each source's cooldown
window and receipt counters, and adapter state through one GENERIC
contract (`internal/foundation/state`): `Collection[T]`, `Expiring[T]`, `Appended[P,
T]` and `Blobs`, composed into one closed inventory, `Stores`, naming every
kind the manager keeps.

A **conformance suite** (`internal/foundation/state/conformance`) is what a backend
passes to exist, driven by the inventory rather than written per kind.

One engine per capability — `Run`, `RunExpiring`, `RunAppended`, `RunBlobs`
— and one entry point, `RunStores`, that walks every field of `Stores` and
fails, naming the field, if one is left unwired.

| Decides | Cannot decide |
|---|---|
| every collection: compare-and-swap writes and refusal of a stale revision, conditional delete (`DeleteAt`) against a stale, current or absent revision, lookup by declared index, a resumable at-least-once change feed, scope isolation between installs | latency or throughput under load |
| `Expiring` kinds (`Signal`): a record past its expiry is invisible to reads and arrives as a delete on the feed | a real kubelet |
| `Appended` kinds (conversation runs): append order, `Grow`'s merge idempotence (an edit applied twice equals once) and commutativity (two edits converge in either order) — the properties that let `Grow` take no revision | anything the feed does beyond what the contract states |
| the whole inventory: a kind removed from `Stores` without a matching fixture fails `RunStores`, naming it | — |

- **Every backend runs the same suite.** The `kube` backend runs it in its
  own package against envtest (`TestStores`), and the `nats` backend runs it
  in its own package against an in-process JetStream server. Both are part
  of the ordinary `go test ./...`.
- **A new backend adds one test calling `conformance.RunStores`** against
  its own `Stores`, never a copy of a scenario. A scenario a backend cannot
  meet is a contract change, not an exception.
- **A kind without a capability skips exactly that scenario.** `Cooldowns`,
  `Receipts` and `AdapterState` declare no index, so the index scenarios
  report skipped for them rather than faking a lookup they cannot serve.

**The bench measures, and gates nothing.** It prints the numbers a backend
decision is made from, one sub-benchmark per field of `Stores`:

```sh
cd platform/manager && go test -run '^$' -bench . -benchmem ./internal/foundation/state/...
```

| Metric | Read it as |
|---|---|
| `ns/op`, `B/op`, `allocs/op` | the cost of the timed write loop |
| `bytes/record(json-proxy)` / `bytes/run(json-proxy)` | the JSON size of one record. A lower bound true of every backend, not the wire size |
| `allocs/write` | allocations of one isolated compare-and-swap update |
| `resident_records` | live records a listing returns at the bench's scale. Zero for a kind with no index (`Cooldowns`, `Receipts`, `AdapterState`) — "resident after a listing" has no meaning for a kind that cannot be listed |

Compare two backends by running the same bench against each. Do not compare
`ns/op` across machines.

## The default backend's system lanes

The conformance suite proves the `nats` backend meets the contract with no
cluster. What a real cluster decides about it — pod loss, quorum loss, a drain,
the import racing an old replica — is the system tier's job, never unit
tests.

| Lane | Decides |
|---|---|
| A state server pod deleted mid-conversation | the conversation completes, no input is lost, the manager stays ready |
| Two of three servers stopped | work is held and `/state/*` reports the outage, not a loss — every record written before is readable once they return |
| A drain of the state servers | the budget allows one eviction and refuses a second while the first server is down. The Eviction API is what a drain issues per pod, and the single-node pack cluster serves it |
| A rolling server image upgrade | two servers stay up throughout and no write fails |
| An install on `kube` upgraded to the default | the conversation, signal and cooldown window opened before the upgrade read back through `/state/*` afterward, and the custom resources stay untouched |
| `stateStore.backend: kube` | the smoke tier passes and the install renders no state server, so the pin is exercised, not only rendered |

The console browser tier (`e2e-live`) adds its own two: the page keeps
rendering, and a thread's unread state survives, across a state server pod
deletion and across that same `kube`-to-`nats` upgrade.

**Both tiers run against the default install.** The default is the thing
tested, not an opt-in configuration a lane reaches for once.

## The command processor conformance suite

The manager accepts work durably and runs it later through the command
processor's Transport contract (`lib/cqrs-command`), independent of the state
store above.

A conformance suite and bench (`lib/cqrs-command/conformance`) walk the
closed queue inventory once each, exactly as the state store's own suite
walks `Stores` — failing, and naming the queue, if one is declared with no
matching coverage.

The `lib/cqrs-test` harness wires the processors for mode-agnostic handler
tests.

| Decides | Cannot decide |
|---|---|
| durable accept, idempotent submit, dedup across every task state, park then release, FIFO with a retry keeping its place, serialization per key under parallel consumers, lease completion through a second handle, lease-lapse redelivery, bounded retry into dead, TTL expiry counting as settled, the hand-over (a peek changes nothing, an idempotent acknowledgement, a final failure), a submit that is one write under a racing consumer, a gap-free resumable feed, dead-letter listing, per-queue statistics | latency or throughput under load, or anything only a real server decides |

- **Both backends run the same suite.** `lib/cqrs-command/memory` runs it in its
  own package. `lib/cqrs-command-nats` runs it against an in-process JetStream
  server, with an inventory of short real durations, because a real broker's
  timers cannot be moved by a fake clock: `Advance` waits. Both are part of the
  ordinary `go test ./...`.
- **Scenarios about a backend's own mechanism run only on it.** The append-only
  scenarios (nothing rewritten, state folded from entries, a lapsed lease with
  no write) run on `lib/cqrs-command/memory`, which keeps an entry log, and skip on
  `lib/cqrs-command-nats`. The per-invocation in-flight cap is checked only on a
  backend that enforces it.
- **The input family has its own scenarios.** A key-scoped claim and a key-scoped waiting read run on both backends, and a purge removes one key and no other. A conversation's inputs surviving a restart is a system lane, and `memory` declares that it does not.
- **`lib/cqrs-command-nats` has its own tests for what the suite cannot see:** two
  replicas holding one sequential convoy in order and one at a time, a stopped
  replica's message moving to another, a handler that outlives its ack wait
  kept alive, an idle convoy queue removed and made again, and a settle from
  another handle ending redelivery.
- **The bench prints real round-trip numbers for each**, same convention as
  the state store's own: `go test -bench=. ./lib/cqrs-command/... ./lib/cqrs-command-nats/...`.

## The command processor's system lanes

What a real cluster decides about the command processor is the system tier's job
(`test/system/async_system_test.go`), never unit tests:

- credential projection and network policy
- a claim completed on a different replica
- ordering under parallel consumers
- restart durability, including conversation inputs waiting on the queue
- the migration sweep moving legacy record inputs while the manager rolls
- a genuine channel failure ending as a final failure in a dead letter

| Lane | Decides |
|---|---|
| The bundle comes up | the credential is kubelet-projected and the NetworkPolicy admits only the manager |
| A replica is force-deleted mid-accept | the claim it held completes on a surviving replica once the lease lapses |
| Two replicas, one conversation | ordering holds — settlement order matches submission order on that key |
| A manager restart, and a rolling bus-server restart | neither loses an accepted task or duplicates its side effect |
| A channel surface that genuinely fails (DNS-unreachable, not mocked) | the adapter reports failed, the message is not redelivered, and it is listed on `/state/dead-letters` |

**Full-tier end-to-end flows** (`test/system/async_e2e_test.go`) cover the
same ground from the HTTP surface inward rather than the cluster outward.

- A signal opens a conversation through its close and delete, every task
  observed reaching `succeeded` in order.
- A cascade delete settles members before the parent.
- Inbound chat arrives through both the Telegram fake Bot API and the
  console channel.
- The restart-survival and backoff-to-dead-letter shapes the system lanes
  decide are proven end to end too.

Both files were written against this change's own working copy. They
compile under the `system` build tag.

**Verify their actual pass/fail by dispatching the cluster tier**, rather
than trusting a local run with no cluster to run them against:

```sh
gh workflow run system-smoke.yml --ref change/async-command-bus
```

Or the full tier, for the lanes above.

## The oracle split

**The real agent runtime is the primary oracle.** The questions worth asking
end to end are ones only an agent can answer: did context survive a gap, is the
answer right, does the bound toolset actually constrain it. Assertions are
closed-form rather than judged:

- a nonce stated in one turn and asked back after a pod restart
- a pod name the test already knows
- a mutation asked for outside the bound toolset, asserted on the OBJECT
  staying unchanged rather than on whatever the agent said about refusing

Every agent-dependent assertion carries
a bounded retry whose count is reported, so a lane that passes while retrying
constantly is visible rather than quietly degrading.

**A stub runtime exists for what no agent exhibits on cue.** A handle that
names nothing, a crash that reports nothing, a stall past the idle TTL, a
storage outage — these are manager mechanisms.

The stub is an instrument for them, not a cost workaround. A test that could
have been written against the real runtime is.

- Its behaviour is scripted by the first word of the input: `echo`, `fail`,
  `stale-context`, `no-context`, `die`, `stall`, `storage-outage`.
- Identical input gives an identical report.
- It is built by the pack only, published by no release, and referenced by
  no chart default.

## No third party is deployed

Every inbound adapter is driven by a captured, scrubbed payload from
`test/fixtures/` — an Alertmanager webhook body POSTed to the adapter's
`/webhook/{source}`, a Telegram `Update` fed to a fake Bot API.

The fake is faithful because `gateway-telegram` forwards updates verbatim:
what it replays is byte-identical to what Telegram would have produced.

The same fixtures are the owning modules' unit-test inputs, so one captured
payload cannot drift between the two suites.

The console is the end-to-end channel: a conforming `ChannelAdapter` with no
third-party dependency, driven through its own HTTP API — the path a person
takes minus the browser — so origination, dispatch, delivery and close run
through production code with nothing simulated.

## Run it yourself

Conformance needs a Go toolchain and nothing else:

```sh
cd platform/manager && go test -tags conformance -count=1 -v ./test/conformance/
```

```powershell
cd platform/manager; go test -tags conformance -count=1 -v ./test/conformance/
```

The pack needs Docker, `k3d`, `kubectl` and `helm` on the PATH:

```sh
cd platform/manager && go test -tags system -count=1 -timeout 45m -v ./test/system/
```

```powershell
cd platform/manager; go test -tags system -count=1 -timeout 45m -v ./test/system/
```

| Variable | Does |
|---|---|
| `SYSTEM_TIER` | `smoke` (default) or `full` — `full` adds the real-runtime lane and the slow lanes |
| `SYSTEM_REUSE=1` | keep an existing cluster and leave it running afterwards — the loop for local iteration |
| `SYSTEM_SKIP_BUILD=1` | with `SYSTEM_REUSE`, images are already built and imported |
| `SYSTEM_ARTIFACT_DIR` | where failure diagnostics land — manager and adapter logs, the pod list, cluster events, every agentops CR as YAML |
| `SYSTEM_BUDGET` | wall-clock budget of the gating tier (default `18m`) — exceeding it fails the run, so growth is visible rather than gradual. Only ever lowered, never raised to accommodate a slower run |
| `CLAUDE_CODE_OAUTH_TOKEN` | the real-runtime lane's credential — absent, that lane reports itself skipped |

On any failure the diagnostics are written unconditionally: a cluster that no
longer exists is unreproducible, and a failure that did not capture its own
context costs a full re-run to learn anything.

**Every CI run of the pack — pass or fail — also appends a report to the
Actions run's own summary page**, built by `.github/scripts/system-report.py`
from the pack's `go test -json` output. A result is readable without opening
the job log.

The two tiers get different depth, matched to how much of each is worth
reading in full:

| Tier | Report level | Because |
|---|---|---|
| `full` | summary — pass/fail/skip counts, total elapsed, and the names of anything that did not pass | it runs nightly across every lane including the real-runtime one, and is the larger of the two |
| `smoke` | full — every test's name, status and elapsed, plus a failing test's captured output | it is short and gates a release, so its detail is cheap and worth having at a glance |

## What the repository must hold

Three workflows share one definition, `.github/workflows/system.yml`, and `ci.yml` runs conformance on its own:

| Workflow | Runs | When |
|---|---|---|
| `ci.yml` | contract conformance only — no cluster | every pull request, reporting through `ci-green` |
| `release.yml` | the smoke tier — once per COMMIT, reused across every tag of a release | on the tagged commit, before anything is published |
| `system-smoke.yml` | the smoke tier | on demand, on any branch |
| `system-full.yml` | the full tier, real-runtime lane included | nightly at 03:17 UTC when master moved since its last successful run, and on demand |

The code review reaches the merge box three ways, and only the first is a
check:

| Question | Answered by |
|---|---|
| did the review run for the head, and finish | `review-clean`, a job in `ci.yml`, through `ci-green` |
| is a review thread still open | branch protection's required conversation resolution, live at merge time |
| has a person answered a dispute the loop posted | no check. The loop's `loop:waiting` label and its summary say so, and the person's comment, or the sweep once the thread is resolved, starts the next round |

Resolving a thread unblocks the merge at once, and nothing needs re-running.

```sh
gh workflow run system-smoke.yml --ref my-branch
gh workflow run system-full.yml
```

```powershell
gh workflow run system-smoke.yml --ref my-branch
gh workflow run system-full.yml
```

One thing exists already and one is a decision:

1. **The repository secret `CLAUDE_CODE_OAUTH_TOKEN`** — the same Claude Code
   token the review workflow already runs on, and the credential the claude
   bundle projects into the runtime. Read only by `system-full.yml`. Pull
   requests never see it. Without it the real-runtime lane reports itself
   skipped and every other lane still runs.
2. **The cadence.** The cron lives in `system-full.yml` and nowhere else. A
   night on which master did not move is skipped, so the spend tracks the
   change rate rather than the calendar.
