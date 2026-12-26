## Why

The manager has no declared structure, and nothing checks one. Every gate the repository has measures behaviour. None measures shape, so shape drifted.

| Symptom | Measured on `master` after #623 |
|---|---|
| One HTTP object holds everything | `httpapi.Server` has about 140 fields and 223 methods, and `server.go` is 1778 lines |
| Domain rules live in unsplit handlers | the reconcile handler is one registered closure in `internal/controller`, and no package is named domain |
| Wiring is one function | `main()` is 563 lines |
| Entry points import each other | `internal/httpapi` imports `internal/controller` |
| A package mixes rules and delivery | `internal/chat/ops.go` is 1603 lines and `router.go` is 986 |
| Nothing checks whole-tree shape | the Go gate judges added lines only. No import rule names a module or a layer |

The review reads one file at a time, so it cannot see a package importing the wrong neighbour. `structure.md` says what each package holds, but not which package may import which.

A second reason is the future. A part of the manager cannot be moved into its own service today, because every part reaches every other part directly.

## What Changes

- **The whole manager becomes a modular monolith.** Everything under `platform/manager/internal` and `cmd/manager` moves into modules with fixed layers. No package is left in the old shape.
- **The layers follow `ardanlabs/service`.** Triggers, handlers, domain rules and foundation, each importing only downward. The layout and the rules are borrowed. No code is imported from it.
- **A module can be moved to its own service later.** Seven rules make that true, and the design states each:
  - a module is a contract package plus a private implementation
  - modules talk only through the command processor and the query processor
  - a module owns its state, and another module reads it through a query
  - messages are serialisable and handlers are idempotent
  - the shared kernel is small
  - each module has its own composition entry
  - a reconciler belongs to the module that owns its kind
- **The handlers move into their modules.** `command-query-processor-library` (#540) already converted the routes, sweeps and reconcilers into commands and queries behind triggers, in its section 5. This change moves each handler into its module and splits the domain rules out of the handlers that still hold them.
- **The structure is checked mechanically.** An import check by layer and by module and whole-tree size limits report through `ci-green`, beside the Go gate that already judges added lines. A build test proves each module starts alone.
- **The same rules reach every way code is written.** A path-scoped rule and skills for hands-on work, the role agents and the fixer for the conveyor, and a cross-file boundary lens for the review.

**Nothing an adopter sees changes.** No CRD field, HTTP route, chart value or adapter contract changes. The existing test tiers pass unchanged, and that is the proof.

## Prerequisites

#540 (`command-query-processor-library`) has merged (#623) and is archived. The library, the handler conversion and the other components' adoption are on `master`.

**The owner overrode the start gate on 2026-12-25.** The branch opens before #537 is done, and #537 is implemented on this branch. The conversations module (section 10) is written only after #537's record is on it. Every other module moves first.

| Issue | Change | What this change needs from it |
|---|---|---|
| #537 | `conversation-inputs-on-convoy-queues` | the conversation record without its hand-built input queue, so the conversations module is designed once |

The four dependency bumps are deferred by the same override (task 1.1): each is a separate PR, rebased on this branch after it merges, and none is merged into it. They are controller-runtime (#362), client-go (#313), apimachinery (#315) and the Prometheus client (#361).

## Delivery

One long-lived branch, merged once. No other manager change runs while it is open, except #537, which is implemented on this branch.

## Capabilities

### New Capabilities

- `manager-module-boundaries`: the manager's modules and layers, what may import what, how modules talk, who owns which state, and the proof that a module can start alone.

### Modified Capabilities

- `continuous-integration`: a pull request is also checked for the manager's import rules, size limits and Go lint, reporting through the always-present check.
- `automated-code-review`: the consolidation also judges a changed file against the module and layer it belongs to, across files.

## Impact

| Area | Change |
|---|---|
| `platform/manager/internal/` | every package moves into a module or the foundation. Import paths change everywhere |
| `platform/manager/cmd/manager/` | `main()` becomes a composition of module entries |
| `platform/manager` tests | about 61 000 lines move with the code they test. Assertions do not change |
| `docs/contracts/actions.md` | gains a module column. Its recorded responses are the proof a moved route answers as before |
| `.github/workflows/ci.yml` | new jobs in `ci-green`'s `needs:` for the import check and the size limits. The Go gate already reports there |
| `.github/scripts/` | the import check and its tests |
| `.claude/rules/` | new `layering.md`. `structure.md` rewrites the manager table. `invariants.md` rewords the state-store door row |
| `.claude/skills/` | new skills for layer types, module contracts and branching |
| `.claude/agents/` | `backend-developer`, `file-reviewer` and `review-coordinator` name the rule and the skills |
| Review routing | the layering rule is routed to readers of `platform/manager/**` |
| `docs/` reference | `docs/testing.md` gains the new checks. `CONTRIBUTING.md` gains the layering section. `docs/CHANGELOG.md` gets an entry with no upgrade step |
| `docs/` reference, unchanged | `docs/concepts.md`, `docs/contracts.md` and `docs/contracts/*` describe no internal package. The documentation task checks each and records that |
| Adopter site | the landing page, `introduction.md`, `getting-started.md`, `installation.md` and `docs/guides/*` describe no internal package. The documentation task checks each and records that |
| `README.md` | unchanged. The documentation task confirms it names no internal package |
