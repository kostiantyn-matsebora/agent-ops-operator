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

### D3. The modules, as a first cut

The first task confirms this table against the real call graph and writes the final one here.

| Module | Owns today's | Kinds it reconciles |
|---|---|---|
| `conversations` | `dispatch`, `conversationtask`, `namewords`, `storagebreaker`, the conversation reconciler, slots and pools, the `/work*` and conversation verb routes | `Conversation` |
| `runtimes` | `runtimepod`, `mcpcompile`, runtime start, mediation, drain, workspace validation | none. It builds pods for `conversations` |
| `signals` | `ingest`, `signalroute`, the signal reconciler and release, `/signal/*` | `SignalSource`, `SignalAdapter` |
| `channels` | `chat` except coordination and pipelines, `/channel/*`, adapter workloads | `Channel`, `ChannelAdapter` |
| `coordination` | `chat/coordinate.go`, `httpapi/coordinate.go`, the coordinator reconciler | `Coordinator` |
| `wiring` | `addressing`, `configschema`, `chat/pipelines.go`, capability and reference validation | `Pipeline`, `AgentCapability` |

`activity`, `metrics`, `control-plane`, `namespace`, `cachescope`, `iconfetch` and `iconsync` go to the foundation. `iconfetch` and `iconsync` arrived with entity-icons after the first cut. Task 1.5 confirms their home.

**The rule that settles a doubtful boundary.** Two things that call each other on every request are one module. A boundary costs a serialised message each way, so it belongs where calls are rare.

Three boundaries are doubtful and the first task decides each by counting calls:

- `runtimes` against `conversations`, since every reconcile builds a pod.
- The adapter workload code, which `ChannelAdapter` and `SignalAdapter` share.
- `AdapterState`, which both `/channel/state` and `/signal/state` write.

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

| Store field | Owner (first cut) |
|---|---|
| `Conversations`, `Runs`, `Blobs` | `conversations` |
| `Signals`, `Cooldowns`, `Receipts` | `signals` |
| `AdapterState` | decided with D3's third doubtful boundary |

The split is not final until `AdapterState` has an owner. Until D3's third doubtful boundary is decided, `AdapterState` stays in the foundation and no module receives it.

A module's composition entry receives its own collections, never the whole `Stores`. So reaching another module's state does not compile.

The record types (`ConversationRecord`, `SignalRecord` and the rest) and their per-kind layouts move into the owner's `store/`. The foundation keeps the generic contract and the generic constructors. Whether both backends open a collection from a layout the module supplies is **to verify** in a spike.

`invariants.md` says the manager's reconcilers read the state store directly. That row is reworded: a module reads its own state directly, and everything else goes through a query. The `/state/*` door for outside readers does not change.

### D7. The kernel is small, and CRD types stay at the edge

`kernel/` holds identifiers, `Namespaces`, and the closed error vocabulary. A type enters it only when three modules need it.

`api/v1alpha1` types are read and written by a trigger (a reconciler) and by a store that maps a kind. A handler receives plain data. A domain package never sees a CRD type.

### D8. Each module composes itself

`module.go` exposes one function. It takes the processors, the module's own collections and the foundation services it needs, and it registers the module's handlers and returns its triggers.

`cmd/manager/main.go` reads configuration, opens the foundation, and calls each module's entry. A future `cmd/<module>/main.go` calls one.

### D9. A reconciler is a trigger of the module that owns the kind

The controller-runtime `Reconcile` is already a trigger that sends a reconcile command (#540). It stays one, and moves to the module that owns the kind. It maps the result to a requeue, as #540's D6 states. Leader election still gates it.

`internal/controller` and `internal/httpapi` stop existing as packages. Their files move to the `trigger/` of the module each serves. A small foundation package keeps the HTTP mux, auth and the leader proxy.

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

The two size numbers are a starting point. The first task measures the manager against them and records the final values here. They are a whole-tree ceiling. The gate's `funlen` already judges added lines, stricter, and stays. The size check catches what predates the gate.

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
| conversation inputs move to a convoy queue | #537, before this change starts |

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

**The start gate was overridden (owner, 2026-12-25).** The branch opens before #537 and the four bumps merge. They land on the branch as they merge. Step 4's `conversations` move waits for #537's record, and its inventory is re-run then. Every other module moves first.

## Risks / Trade-offs

- **[A behaviour changes by accident in a move this large]** → tests move with their code and their assertions are not edited. The action table pins every response. The full tiers are recorded before and compared after.
- **[A cross-module call is slower and wordier than a function call]** → D3's rule puts a boundary only where calls are rare. The first task counts them.
- **[A long branch drifts from `master`]** → nothing else touches the manager while it is open, except #537 merging into the branch. The bumps land on the branch as they merge.
- **[Extractable is claimed and not true]** → the module start test composes each module alone. A remote sender for sync commands is stated as not built.
- **[The record types cannot leave `internal/state`]** → the spike in step 1 decides before any module moves. If they cannot, they stay in the foundation as a storage schema and D6's ownership is enforced by the collections a module is given.
- **[The size limits are wrong]** → the first task measures before the numbers bind.
- **[A test reached into something that is now private]** → the test moves to the package that owns the thing. Each such case is listed in the pull request.

## Migration Plan

D14 is the sequence. Nothing is deployed differently: one image, one Deployment, the same routes.

Rollback is a revert of the one merge commit. No stored state changes shape, so an older manager reads what a newer one wrote.

## Open Questions

- The final names of the three skills.
- Whether `activity` is foundation or a seventh module. It does not change the approach, and the first task settles it.
