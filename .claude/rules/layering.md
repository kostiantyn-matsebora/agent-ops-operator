---
paths:
  - "platform/manager/**"
---

## Layering (the manager's modules and layers)

**The manager is six modules, each in five layers.** Every package of `platform/manager/` has one place in the table below, and an import goes down or across the contract, never up.

**`platform/manager/layering.json` is the one source.** The table below is generated from it by `.github/scripts/layering-rule.py`, and `make -C platform/manager layers` fails a build that breaks it. This file says what the table cannot.

### Where each kind of code goes

| Layer | Holds | Never holds |
|---|---|---|
| `trigger` | the door: an HTTP route, a controller `Reconcile`, a watch, a timer. It decodes the input and sends one command or runs one query, which a handler serves, and imports no handler | a decision, a loop over business data, a store call |
| `handler` | one use case: it loads state, calls the domain, saves, and sends the next command | a rule of its own, an HTTP or Kubernetes type |
| `store` | the storage edge: a state record (`internal/foundation/state`'s `Collection[T]` and its record types) and a CRD type (`api/v1alpha1`), mapped to and from the domain's own types | a decision |
| `domain` | the rules, as pure functions and plain types | I/O, a client, the clock read directly, HTTP, Kubernetes, NATS, a CRD type |
| `contract` | the plain data and the interface another module may use | a live object, a client, a store, a channel |
| composition | the module's root package: it builds the layers and returns the contract | logic |

**The kernel** (`internal/kernel/`) is what every module shares and has no module's meaning. **The foundation** (`internal/foundation/`) is generic mechanics with no domain at all.

### Rules every author keeps

1. **A module is reached through its contract only.** Another module's trigger, handler, store and domain are private.
2. **Modules talk through the command and query processors.** A handler of one module sends a command or runs a query that another module registered, and imports nothing from it but the contract types.
3. **A rule lives in the domain.** A trigger or a handler that needs a decision calls a domain function, and a new decision is a new domain function with its own test.
4. **A contract type is plain data.** A field that holds a client, a store or any other live object belongs in the layer that builds it.
5. **The storage edge is a state record or a CRD type.** It is mapped to a domain type in the `store` layer, and no layer above sees the record.
6. **A package that is not in the table fails the check.** Add it to `layering.json` in the same change, never to the baseline.

### Skills and targets

| Name | Use it for |
|---|---|
| `manager-layer-types` | which type a layer owns, and the mapping at each edge |
| `manager-module-contract` | what a module's contract holds, and how a module is extended |
| `go-branching-flow` | how a decision is laid out in a function |
| `make -C platform/manager layers` | the size and import checks, before you hand back |
| `make -C platform/manager test` | build, vet and the whole suite |
| `make -C platform/manager lint` | the Go gate on the lines you added |

### The generated table

<!-- layering:begin (generated from platform/manager/layering.json by .github/scripts/layering-rule.py, never hand-edited) -->

#### The layers

| Layer | Rank | Same module | Other modules | Foundation |
|---|---|---|---|---|
| `main` | 6 | none | `composition`, `trigger`, `contract` | yes |
| `composition` | 5 | `trigger`, `handler`, `store`, `domain`, `contract` | `contract` | yes |
| `trigger` | 4 | `contract` | none | yes |
| `handler` | 3 | `domain`, `store`, `contract` | `contract` | yes |
| `store` | 2 | `domain`, `contract` | none | yes |
| `contract` | 1 | none | none | no |
| `domain` | 1 | `contract` | none | no |
| `foundation` | 0 | none | none | yes |

#### What a layer may not import

| Scope | Prefixes |
|---|---|
| `domain` | `net/http`, `k8s.io/`, `sigs.k8s.io/`, `github.com/nats-io/`, `github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats`, `{module}/api/` |
| `contract` | `net/http`, `k8s.io/`, `sigs.k8s.io/`, `github.com/nats-io/`, `github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats`, `{module}/api/` |
| `kernel` | `net/http`, `k8s.io/`, `sigs.k8s.io/`, `github.com/nats-io/`, `github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs-command-nats`, `{module}/api/` |

#### Where each package sits

| Group | Packages |
|---|---|
| `main` | `cmd/manager/...` |
| `crd` | `api/v1alpha1` |
| `kernel` | `internal/kernel/...` |
| `foundation` | `internal/foundation/...` |
| `harness` | `test/...` |

#### The modules

| Module | Composition | Contract | Trigger | Handler | Store | Domain |
|---|---|---|---|---|---|---|
| `conversations` | `internal/conversations` | `internal/conversations/contract` | `internal/conversations/trigger/...` | `internal/conversations/handler/...` | `internal/conversations/store/...` | `internal/conversations/domain/...` |
| `runtimes` | `internal/runtimes` | `internal/runtimes/contract` | `internal/runtimes/trigger/...` | `internal/runtimes/handler/...` | `internal/runtimes/store/...` | `internal/runtimes/domain/...` |
| `signals` | `internal/signals` | `internal/signals/contract` | `internal/signals/trigger/...` | `internal/signals/handler/...` | `internal/signals/store/...` | `internal/signals/domain/...` |
| `channels` | `internal/channels` | `internal/channels/contract` | `internal/channels/trigger/...` | `internal/channels/handler/...` | `internal/channels/store/...` | `internal/channels/domain/...` |
| `coordination` | `internal/coordination` | `internal/coordination/contract` | `internal/coordination/trigger/...` | `internal/coordination/handler/...` | `internal/coordination/store/...` | `internal/coordination/domain/...` |
| `wiring` | `internal/wiring` | `internal/wiring/contract` | `internal/wiring/trigger/...` | `internal/wiring/handler/...` | `internal/wiring/store/...` | `internal/wiring/domain/...` |

<!-- layering:end -->

**The import check and the review split the work.**

- `make layers` and the `layering` job fail an import that breaks the table. That failure is its own work item.
- The review judges what the check cannot: a rule inside a trigger, a handler holding a rule, a contract type holding a live object.
