## Context

See `proposal.md` for the why. These are the facts the decisions rest on.

| Fact | Where |
|---|---|
| The manager's `internal/` holds about 38 000 lines of code and 61 000 lines of tests | `platform/manager/internal` |
| Four packages hold most of it: `state` (10 000), `httpapi` (8300), `controller` (6800), `chat` (5300). The bus is now `lib/cqrs-command` and `lib/cqrs-command-nats` | line counts, tests excluded |
| `state` imports nothing else under `internal/`, and has two backends and a conformance suite | `go list` import graph |
| `httpapi` imports 13 of the manager's own packages, `controller` 14 and `chat` 8 | `go list` import graph |
| `state.ConversationRecord` and `state.SignalRecord` are named in `chat` (88 places), `controller` (94), `httpapi` (82) and `signalroute` (27) | grep |
| The manager's routes, sweeps and reconcilers are already commands and queries behind triggers. `internal/conversationtask` holds the conversation verb commands | #540 section 5, merged in #623 |
| `state.Stores` is one closed inventory of seven fields, opened by one function per backend over per-kind layouts | `internal/state/stores.go`, `internal/state/kube/open.go` |
| `command-query-processor-library` defines three layers: triggers, the application layer (the processors and message contracts) and handlers | its archived `design.md` D10 |
| That change makes sync or async a property of the command, which the caller cannot choose | its archived `design.md` D4 |
| `ardanlabs/service` layers a service as `api`, `app`, `business` and `foundation`, forbids one domain importing another, and states the rules in agent skills | its `AGENTS.md` and `.agents/skills/` |
| That starter kit's CI runs tests, `go vet`, `staticcheck` and `govulncheck`. It checks no import rule | its `.circleci/config.yml` |
| The Go gate runs `golangci-lint` per module on the lines a change adds, with `staticcheck`, `funlen` (60 lines, 40 statements) and three `depguard` import rules. It reports through `ci-green` | `.golangci.yml`, `.github/actions/go-lint` |
| The review's `file-reviewer` reads one file with no other file in view | `.claude/agents/file-reviewer.md` |

## Goals / Non-Goals

**Goals:**

- Every package of the manager has one layer and one owner, and a program can say which.
- A module's code can be lifted into its own binary without editing another module.
- A violation fails a required check, whoever or whatever wrote it.
- Nothing an adopter can observe changes.

**Non-Goals:**

- No module is moved to its own service here. The change makes it possible and proves it by a test.
- No remote transport for a sync command. That is the client side of the library, an open question of #540.
- No events between modules. The library has none.
- No layering of the other Go components. They adopt the library under #540, and their layout is a later change.
- No local cluster loop such as `dev-up`. That is a later change.
- No change to a CRD, a route's wire shape, a chart value or a contract page.

## Decisions

### D1. Four layers, named for what this repository already calls them

The layers are those of `ardanlabs/service`. The names follow `command-query-processor-library`, so one vocabulary covers both changes.

| Layer | Holds | `ardanlabs/service` calls it | May import |
|---|---|---|---|
| **Trigger** | an HTTP route, a reconciler's `Reconcile`, a sweep, a timer, a queue consumer. It decodes, calls a processor and encodes | `api` | the module's contract types, foundation |
| **Handler** | one command or one query. It orchestrates and holds no rule of its own | `app` | domain, the module's store, other modules' contracts, foundation |
| **Domain** | the rules. Pure functions and types over plain data | `business` | the shared kernel only |
| **Foundation** | the library, the generic state contract and its backends, the bus backends, namespaces, metrics, auth | `foundation` | nothing above it |

A layer imports downward only. A domain package imports no HTTP, no Kubernetes client, no NATS and no CRD type.

The table (`layering.json`, task 2.1) ranks these finer:

- A module's `store/` sits between handler and domain.
- Its `contract/` sits at the domain's rank.
- Its `module.go` (composition) and `cmd/manager` (main) sit above the trigger.
- The kernel and CRD types are groups any layer may import, save where `deny_imports` forbids a prefix.

Rejected: the starter kit's own names. `app` and `business` would sit beside "the application layer" that #540 already uses for the library, and two meanings of one word is how `structure.md` drifts.

### D2. Module first, layers inside

```
platform/manager/internal/
  <module>/
    contract/    commands, queries, results and plain data. The only package another module imports
    trigger/     routes, reconcilers, sweeps, consumers of this module
    handler/     one file per command or query
    domain/      the rules
    store/       this module's record types and its layouts
    module.go    the composition entry
  kernel/        identifiers, Namespaces, the error vocabulary
  foundation/    everything in D1's last row
```

Moving a module to its own service is then moving one directory and writing one `main`.

Rejected: layer first, as the starter kit has it (`app/domain/<x>app`, `business/domain/<x>bus`). A module would be spread over three trees, and extraction would be a search.

### D3. The modules, settled against the call graph

Task 1.4 extracted the import graph (`go list -json`) and counted the calls across each doubtful boundary. These are the final tables.

| Module | Owns today's | Kinds it reconciles |
|---|---|---|
| `conversations` | `dispatch`, `conversationtask`, `namewords`, `storagebreaker`, `chat/router.go` (chat origination), `signalroute/conversation.go` (signal origination), the conversation reconciler, slots and pools, the `/work*` and conversation verb routes | `Conversation` |
| `runtimes` | `runtimepod`, `mcpcompile`, runtime start, mediation, drain, workspace validation | none. It builds pods for `conversations` |
| `signals` | `ingest`, `signalroute/route.go` (Admit/Route), the signal reconciler and release, `/signal/*` | `SignalSource`, `SignalAdapter` |
| `channels` | `chat` delivery (`ops.go`, `fanout.go`, `handover.go`, `delivery.go`, `message.go`, `moves.go`, `provider.go`, `token.go`, `vocabulary.go`), `/channel/*` | `Channel`, `ChannelAdapter` |
| `coordination` | `chat/coordinate.go`, `httpapi/coordinate.go`, the coordinator reconciler | `Coordinator` |
| `wiring` | `addressing`, `configschema`, `chat/claimant.go`, `chat/pipelines.go`, `chat/addressed.go`, `capability_validate.go`, `expectedrefs.go` | `Pipeline`, `AgentCapability` |

**Foundation.** `activity`, `metrics`, `control-plane`, `cachescope`, `iconfetch`, `iconsync`, `reconcilers`, `claimants`, `capspec`, `inputqueue`, the generic half of `state` with its backends, the HTTP mux/auth/leader proxy (`httpmux`), and the shared adapter workload renderer.

**The rule that settles a doubtful boundary.** Two things that call each other on every request are one module. A boundary costs a serialised message each way, so it belongs where calls are rare.

The three doubtful boundaries, decided by the counts:

| Boundary | Count | Decision |
|---|---|---|
| `runtimes` against `conversations` | 43 external `runtimepod.X` references, 15 of them naming/labels (`PodName`, `Label*`) | KEEP separate. The calls are one-way (`runtimepod` imports only `mcpcompile`+`state`) and per pod provisioning, not per request. Naming/labels move to the kernel as a shared vocabulary the `conversations` module and the `runtimes` module both read, leaving the real `Build`/`ResolveFor`/`SnapshotFor` calls behind a sync query |
| adapter workload shared by `ChannelAdapter`/`SignalAdapter` | 3 call sites (channeladapter 1, signaladapter 2) | FOUNDATION. 332 lines of fixed-posture workload rendering, no per-kind rules. A module contract for three rare calls earns nothing |
| `AdapterState`, written by `/channel/state` and `/signal/state` | 39 references across `httpapi` + `controller` | FOUNDATION-owned. An opaque per-adapter KV mechanism, not either module's domain state. Both reach it through a foundation service, never through each other (D6) |

`activity` is foundation: a declared-lossy telemetry ring buffer, observed by `metrics` and read by `httpapi`, owning no kind. `iconfetch`/`iconsync` are foundation: a shared icon-resolution mechanism called from many kinds' reconcilers, owning no kind of its own.

**Origination is conversations, not channels or signals.**

- `chat/router.go` (986 lines) and `signalroute/conversation.go` create conversations. They move to `conversations`.
- The signals module keeps the routing decision (`route.go` Admit/Route).
- The channels module keeps delivery.
- `signalroute`'s 48 calls into `chat`/`dispatch`/`runtimepod`/`namewords` are not a boundary problem. The origination half moves to conversations. The routing half reaches conversations through a command.

**The handlers #540 already wrote (task 1.2 inventory).** Every route is a binding over a registered command or query. The move relocates each registration and its handler into the owning module. None is written again.

| Surface | Registrations today | Target module |
|---|---|---|
| Conversation verbs (close/exit/reopen/delete/reset-context/escalate) | `conversationtask` commands, the `conv` queue consumer (`main.go`), `httpapi/conversationtasks.go` bindings | conversations |
| Reconcile handlers (9 kinds) | `command.Register` in each `*_controller.go` | the kind's owning module |
| `/work`, `/work/done`, `/work/context` | `httpapi/workdone_commands.go`, `contextreport_commands.go`, `handleWork` | conversations |
| `/signal/*`, the `in.signal` consumer | `httpapi/signal_commands.go`, `api.IngestProcessor()`, `signalroute` | signals |
| `/channel/*`, ops ack/done, state, read, status | `httpapi/ops_commands.go`, `state_commands.go`, `read_commands.go`, `status_commands.go`, chat delivery | channels |
| `/coordinate/*` | `httpapi/coordinate_queries.go`, the coordinate commands | coordination |
| `/pipelines/{name}/resolved`, the wiring queries | `httpapi/pipeline_queries.go`, `channels_queries.go` | wiring |
| Orphan sweep | `controller/orphansweep.go` | conversations |
| `/state/*` reads | `httpapi/queries.go`, `state_commands.go` | the owning module serves its kind. `tasks`/`activity`/`status` are foundation |

### D4. A module is a contract and a private implementation

`contract/` holds what a module accepts and returns: its command and query types, their results, and plain data types. It imports the kernel and the library's base contracts, and nothing else.

Another module imports `contract/` only. It never imports `handler/`, `domain/`, `store/` or `trigger/`.

A type in `contract/` is plain data. It carries no CRD type, no record type and no pointer to a live object, so it can cross a process boundary unchanged.

### D5. Modules talk through the processors, and nothing else

A handler that needs another module sends a command or executes a query from that module's `contract/`. It makes no direct call.

| Need | Uses | When the target module is extracted |
|---|---|---|
| change another module's state, result not needed now | an async command | routing changes from in-process delivery to the bus. No caller changes |
| change it and need the result | a sync command | needs a remote sender, which #540 leaves open (D8 there) |
| read it | a query | needs a remote sender, as above |

The caller cannot tell where the handler runs. That is the property #540's D4 already gives, and it is why this change builds on it.

### D6. A module owns its state

Each field of `state.Stores` gets one owner. The owner reads and writes it directly. Every other module reads it through a query and changes it through a command.

| Store field | Owner |
|---|---|
| `Conversations`, `Runs`, `Blobs` | the foundation (a shared mechanism, see below) |
| `Signals`, `Cooldowns`, `Receipts` | `signals` |
| `AdapterState` | the foundation (a shared mechanism, D3) |

`AdapterState` is the foundation's: an opaque per-adapter KV both adapter kinds write. They reach it through a foundation service, never through each other and never as a collection of their own.

**`Conversations`, `Runs` and `Blobs` are foundation-shared too (owner decision).** The conversation record is genuinely shared, so it stays in `foundation/state` as a shared storage schema (the `AdapterState` pattern).

- `channels` writes thread read marks and run-delivered markers. `coordination` reads the causedBy tree and budgets. `runtimes` takes the record to build a pod. `httpapi` serves it through `/state`.
- Moving the record into `conversations/store` would turn each of those into a cross-module state read and force a contract rewrite of three completed modules.
- The `conversations` module owns the conversation **logic** (origination, verbs, reconciler, dispatch, sweeps) and is composed with the foundation handles. It does not own the collection exclusively.
- A record only one module touches still moves to that module's `store/` — `signals` did.

A module's composition entry receives its own collections, never the whole `Stores`. So reaching another module's state does not compile.

The record types a single module owns (`SignalRecord` and the rest), their declarations, indexes and per-kind layouts move into the owner's `store/`. The shared conversation/run/blob records stay in `foundation/state`. The foundation keeps the generic contract and the generic constructors.

**Spiked (task 1.7), both backends pass.** A module-style package outside `internal/state` supplied its own `CooldownWindow` layout to each backend, and the state conformance suite passed for that kind.

- kube's exported `Open[T]` takes a `Layout[T]` directly. A module supplies its own today.
- nats's generic `newCollection` takes a `Layout[T]` too, but only `OpenStores` is exported. The change adds a per-kind nats opener symmetric to `kube.Open`.

The closed-inventory assembly (`OpenStores`) moves toward the composition (D8): each module opens its own collections, and `main` gathers them.

`invariants.md` says the manager's reconcilers read the state store directly. That row is reworded: a module reads its own state directly, and everything else goes through a query. The `/state/*` door for outside readers does not change.

### D7. The kernel is small, and CRD types stay at the edge

`kernel/` holds identifiers, `Namespaces`, and the closed error vocabulary. A type enters it only when two or more modules need it and neither owns it.

`api/v1alpha1` types are read and written by a trigger (a reconciler) and by a store that maps a kind. A handler receives plain data. A domain package never sees a CRD type.

### D8. Each module composes itself

`module.go` exposes one function. It takes the processors, the module's own collections and the foundation services it needs, and it registers the module's handlers and returns its triggers.

`cmd/manager/main.go` reads configuration, opens the foundation, and calls each module's entry. A future `cmd/<module>/main.go` calls one.

### D9. A reconciler is a trigger of the module that owns the kind

The controller-runtime `Reconcile` is already a trigger that sends a reconcile command (#540). It stays one, and moves to the module that owns the kind. It maps the result to a requeue, as #540's D6 states. Leader election still gates it.

`internal/controller` and `internal/httpapi` stop existing as packages. The controller's reconcilers move to the `trigger/` of the module each serves.

The HTTP handlers move to `cmd/manager/httpapi`, the composition's HTTP edge. It imports the module composition roots, which re-export the handlers it serves. The edge thus reaches a module through its composition layer, not its internals. Per-module `trigger/` distribution is a follow-up.

The foundation keeps the HTTP mux, auth and the leader proxy (`foundation/httpmux`).

### D10. One machine-readable table, read by everything

`platform/manager/layering.json` lists each module, each layer and the allowed edges. It is the only place the rule is stated as data.

| Reader | Uses it to |
|---|---|
| the import check | fail a forbidden edge |
| `.claude/rules/layering.md` | print the table, generated, never typed |
| the skills | name the package a new file belongs in |
| the review's boundary lens | judge a changed file against its module |

### D11. The checks

| Check | Fails when | Reports through |
|---|---|---|
| Import check | a package imports upward, or imports another module's non-contract package, or is listed in no module | `ci-green` |
| Size limits | a function passes 100 lines or a non-test file passes 600 | `ci-green` |
| Module start test | a module, composed alone with the memory bus and its own state, fails to start, or a call to an absent module panics instead of refusing | the manager's unit tests |

**Lint is the existing Go gate.** `.golangci.yml` runs `golangci-lint` per module on the lines a change adds. It already reports through `ci-green`. This change adds no linter job.

The import check is a script under `.github/scripts/` with its own tests, reading `go list -json`. It prints file, line and rule. The gate's three `depguard` rules stay. The import check adds the module and layer edges they do not name.

During the branch the check reads a **baseline** of known violations.

- A violation outside the baseline fails.
- A baseline entry that no longer occurs fails, so the baseline only shrinks.
- The last task deletes the baseline and the code that reads it. The merged check has no exception path.

The two size numbers are a starting point. They are a whole-tree ceiling. The gate's `funlen` already judges added lines, stricter, and stays. The size check catches what predates the gate.

**Measured (task 1.8).** 206 non-test non-generated files, 2225 functions and closures. **6** pass 100 lines, **14** pass 600. The limits stay **100** and **600**.

#540's conversion already split the large entry-point functions. What remains is file size. The worst, each split into its module's layers by the move:

| File | Lines | Module that splits it |
|---|---|---|
| `controller/conversation_controller.go` | 2053 | conversations |
| `httpapi/server.go` | 1778 | foundation + every module's trigger |
| `chat/ops.go` | 1603 | channels |
| `api/v1alpha1/conversation_types.go` | 1374 | CRD types, split across files in place |
| `chat/coordinate.go` | 1067 | coordination |
| `chat/router.go` | 986 | conversations |
| `cmd/manager/main.go` | 783 | the composition (D8) |

The six functions over 100 lines: `main` (563), `NewFakeManager` (131), `OpenStores` (119), `createRuntimePod` (116), `valuesYAML` (111), `toRecord` (102).

`platform/manager/Makefile` gets `test`, `lint` and `layers` targets. CI, the skills and the role agents all call these, so there is one spelling of each command.

### D12. The rules reach every way code gets written

| Process | What is added |
|---|---|
| Hands-on, in pi or Claude Code | `.claude/rules/layering.md`, path-scoped to `platform/manager/**`. Three skills in `.claude/skills/`: `manager-layer-types`, `manager-module-contract`, `go-branching-flow` |
| Conveyor | `backend-developer` and the fixer's prompt name the rule and the skills. A failed import check is a required check, so the fixing loop already treats it as work |
| Review | the layering rule is routed to readers of `platform/manager/**`. `review-coordinator` gets a boundary lens, since it sees across files and `file-reviewer` does not |

The skills are adapted from `ardanlabs/service`'s `layered-architecture-types`, `business-layer-extensions` and `branching-logic-flow`. Its storage edge is a SQL row. Ours is a state record and a CRD type, and the skills say so.

### D13. How this change shares work with #540 and #537

| Work | Done in |
|---|---|
| the library, the sync mode, the query processor, the action table | #540, sections 1 to 4 |
| the manager's routes, sweeps and reconcilers become handlers | #540, section 5, merged in #623. This change moves each handler into its module, one module at a time |
| the other Go components adopt the library | #540, section 6 |
| conversation inputs move to a convoy queue | #537, implemented on this branch before the conversations move (the D14 override) |

The action table (`docs/contracts/actions.md`) gains a module column here. Its recorded responses are the proof that a moved route answers as before.

### D14. The order on the branch

| Order | Step | Proof |
|---|---|---|
| 1 | Inventory and spikes: the call graph, the final D3 and D6 tables, the layout spike | the tables are written here |
| 2 | The guard: `layering.json`, the checks with a baseline, the rule, the skills, the agent routing | the checks pass on the baseline and fail on a planted violation |
| 3 | The foundation and the kernel | every test passes with only imports changed |
| 4 | `wiring`, then `signals`, `channels`, `coordination`, `runtimes`, and `conversations` last | per module: its tests pass, its action-table responses are unchanged, its baseline entries are gone |
| 5 | `cmd/manager` becomes a composition. `httpapi`, `controller` and `chat` are deleted | no file remains in them |
| 6 | The baseline is empty and is deleted | the check has no exception path |
| 7 | The full tiers, compared with the run recorded before step 3 | same tests, same results, coverage not lower |

The least coupled module moves first so the pattern is proved cheaply. `conversations` moves last because every other module calls it.

**The start gate was overridden (owner, 2026-12-25).** The branch opens before #537 is done, and #537 is implemented on this branch.

Step 4's `conversations` move waits for #537's record, and its inventory is re-run then. Every other module moves first.

The four dependency bumps (#362, #313, #315, #361) are deferred to separate PRs rebased on this branch, and are not merged into it (task 1.1).

## Risks / Trade-offs

- **[A behaviour changes by accident in a move this large]** → tests move with their code and their assertions are not edited. The action table pins every response. The full tiers are recorded before and compared after.
- **[A cross-module call is slower and wordier than a function call]** → D3's rule puts a boundary only where calls are rare. Task 1.4 counts them.
- **[A long branch drifts from `master`]** → nothing else touches the manager while it is open, except #537 merging into the branch. The four deferred bumps rebase onto it as separate PRs.
- **[Extractable is claimed and not true]** → the module start test composes each module alone. A remote sender for sync commands is stated as not built.
- **[The record types cannot leave `internal/state`]** → RESOLVED by the task 1.7 spike: both backends open a collection from a module-supplied layout and pass conformance. nats gains a per-kind opener (D6). The fallback — records stay in the foundation as a storage schema — is not needed.
- **[The size limits are wrong]** → task 1.8 measures before the numbers bind.
- **[A test reached into something that is now private]** → the test moves to the package that owns the thing. Each such case is listed in the pull request.

## Migration Plan

D14 is the sequence. Nothing is deployed differently: one image, one Deployment, the same routes.

Rollback is a revert of the one merge commit. No stored state changes shape, so an older manager reads what a newer one wrote.

## Open Questions

- The final names of the three skills.
- Whether `activity` is foundation or a seventh module. It does not change the approach, and the first task settles it.
