---
paths:
  - "**/*.go"
  - ".golangci.yml"
---

## Go (conventions and patterns)

**Sources.** Effective Go and Go Code Review Comments, the Google Go Style Guide, the Uber Go Style Guide, *100 Go Mistakes*, and the Ardan Labs `service` layering the manager is moving to. Where they disagree, the order is the one listed.

**Checked by tools, not by memory.** A rule below that a tool can enforce is enforced in CI by `golangci-lint` with the root `.golangci.yml`.

| Tool | Enforces |
|---|---|
| `gofmt`, `goimports` | formatting and import grouping |
| `govet`, `staticcheck`, `revive`, `gocritic` | correctness, idioms, 5 arguments, 3 results, no flag parameter, no bare return, early return |
| `perfsprint`, `prealloc`, `usestdlibvars`, `copyloopvar`, `unconvert`, `misspell` | the plain form: `errors.New`, preallocated slices, `http.MethodGet`, no needless conversion |
| `cyclop`, `gocognit`, `funlen`, `nestif` | complexity 10, cognitive 12, 60 lines, 40 statements, nesting 4 |
| `errcheck`, `errorlint`, `wrapcheck` | errors checked, wrapped with `%w`, compared with `errors.Is`/`As` |
| `gosec`, `bodyclose`, `noctx`, `contextcheck` | security, closed bodies, context on every request |
| `exhaustive`, `forcetypeassert`, `nilnil` | closed enums, no unchecked assertion, no `nil, nil` |
| `gochecknoglobals`, `gochecknoinits` | no hidden global state |
| `depguard` | layer boundaries |
| `thelper`, `tparallel` | `t.Helper()` in a helper, `t.Parallel()` used consistently |

**The limits are the evidence.** `.github/tests/go-quality/canary.sh` feeds the linter a known piece of spaghetti and a forbidden import. Loosening a limit until it passes fails that test.

**The ratchet.** CI and the edit hook judge only the lines a change adds or touches, both against `origin/master`'s merge base. Existing code is cleaned up apart from the change that touches it.

- **A touched function is the author's to fix.** The ratchet reports a line, and the remedy is the whole function.
- **A suppression names its linter and its reason.** `//nolint:gosec // fixed argv, no input` passes. A bare `//nolint` fails `nolintlint`.

### Design

- **DRY — every piece of knowledge lives in one place.**
  - Generic mechanics live in the libs. An application holds only its domain.
  - A helper identical to a library function is deleted, not kept beside it.
  - The same rule spelled into two handlers is one constant or one function,
    never two copies.
- **KISS — the plain version wins.** No abstraction the problem does not
  force. The simplest code that satisfies the contract.
- **YAGNI — build what is needed now.** No speculative API, no unused helper, no
  wrapper kept for a caller that does not exist. Delete it. Git keeps history.
- **Accept interfaces, return structs.** The interface is declared by the consumer, small, and named for the behaviour.
- **A package is a layer or a concept, never `util`, `common` or `helpers`.** A helper lives with the code that owns its concept.
- **Dependencies are injected through the constructor.** No package-level state, no `init()` side effects, no singletons.
- **Functional options for optional configuration.** A constructor with more than five parameters takes a config struct or options.
- **The zero value is useful, or the type has a constructor.** Never half-built structs.
- **Dependencies point inward.** `depguard` holds the boundaries in `.golangci.yml`, and `structure.md` names them.
- **A vendor client is imported by its adapter alone.** The core imports a port.

### Concurrency

- **Every goroutine has an owner who stops it.** Tie it to a `context.Context` or an `errgroup`, and never start one you cannot wait for.
- **`context.Context` is the first parameter and is never stored in a struct.**
- **The sender closes a channel.** The receiver never does.
- **Share memory by communicating, or guard it with one mutex beside the data it protects.** Never copy a mutex.
- **Tests run with `-race`.**

### Errors

- **Wrap with context and `%w`.** `fmt.Errorf("claim %s: %w", id, err)` names what was being done.
- **Sentinel and typed errors for what a caller can act on.** Compare with `errors.Is` and `errors.As`.
- **Handle an error once.** Log it or return it, never both.
- **No `panic` outside `main` and impossible states.** A library returns an error.
- **An error string is lower case with no trailing punctuation.**

### Functions and types

- **One job per function.** Early returns, guard clauses, nesting no deeper than four.
- **No boolean flag arguments.** Two behaviours are two functions.
- **No magic strings — anywhere, even used once.** Name every wire and
  protocol string once, never spell it at each use.
  - A named constant for JSON field, path and query parameter names.
  - A named constant for SSE event, queue and env var names.
  - A typed constant with `iota` for a closed enum.
  - Reviewer-enforced — no lint tool catches a repeated literal.
  - A field renamed in one handler and missed in another is the failure.
- **A named type for a domain value.** `type ConversationID string` beats a bare `string`.
- **Check every type assertion with the comma-ok form.**
- **Preallocate a slice or map whose size is known.**
- **Never return a typed nil in an interface.**

### Naming and comments

- **A name says what a thing is.** Short in a short scope, descriptive in a wide one.
- **No stutter.** `chat.Router`, never `chat.ChatRouter`.
- **A doc comment starts with the name it documents and states the contract and the why.** A comment that restates the code is deleted.
- **No dead code and no commented-out code.** Git keeps history.

### Tests

- **Table-driven, with named cases and `t.Run`.** One reason to fail per case.
- **Fakes at the interface, not mocks.** A test checks behaviour, not call order.
- **`t.Helper()` in a helper, `t.Cleanup` registered before the risky call, `t.Parallel()` where nothing is shared.**
- **No `time.Sleep` to wait.** Wait on a condition with a deadline.
- **A fuzz test for a parser.**
- **`test-coverage.md` owns what must be covered.**

### Review names the pattern

**A finding names the anti-pattern AND the pattern to use instead.** "Too complex" is not a finding. A tool flags the symptom and the reviewer picks the remedy from the table.

### Anti-patterns that fail review

| Anti-pattern | Instead |
|---|---|
| god struct or package | split by responsibility |
| package-level mutable state | inject it |
| interface declared beside its only implementation | declare it where it is consumed |
| `interface{}` or `any` carrying a known shape | a type or a generic |
| stringly-typed code | a named type with constants |
| a wire string spelled at each use (`"value"`, `r.PathValue("key")`) | one named constant per field/param/event |
| `init()` doing work | an explicit constructor called from `main` |
| goroutine with no stop | a context or an `errgroup` |
| `if err != nil { log; return err }` | return it once, log at the edge |
| `err.Error()` compared to a string | `errors.Is` or `errors.As` |
| a function that validates and builds | a parser and a separate validator |
| a long `if` chain over a type or code | a `switch` with `exhaustive`, or a map of handlers |
| channel used as a lock | a mutex |
| `time.Sleep` in a test | a condition with a deadline |
| clever one-liner | the plain version |
