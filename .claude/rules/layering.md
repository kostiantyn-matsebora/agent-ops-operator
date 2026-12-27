---
paths:
  - "platform/manager/**"
  - "platform/console/**"
---

## Layering (the manager's and the console backend's modules and layers)

**Two roots, one rule.** `platform/manager/` and `platform/console/` each hold a `layering.json` in one table format, one import check (`.github/scripts/layering-check.py --root <root>`) and one generated table below. Read the section of the root you are in. The console's frontend (`ui/`) is outside both.

### The manager

**The manager is six modules, each in five layers.** Every package of `platform/manager/` has one place in the table below, and an import goes down or across the contract, never up.

**`platform/manager/layering.json` is the one source.** The table below is generated from it by `.github/scripts/layering-rule.py`, and `make -C platform/manager layers` fails a build that breaks it. This file says what the table cannot.

#### Where each kind of code goes

| Layer | Holds | Never holds |
|---|---|---|
| `trigger` | the door: an HTTP route, a controller `Reconcile`, a watch, a timer. It decodes the input and sends one command or runs one query, which a handler serves, and imports no handler | a decision, a loop over business data, a store call |
| `handler` | one use case: it loads state, calls the domain, saves, and sends the next command | a rule of its own, an HTTP or Kubernetes type |
| `store` | the storage edge: a state record (`internal/foundation/state`'s `Collection[T]` and its record types) and a CRD type (`api/v1alpha1`), mapped to and from the domain's own types | a decision |
| `domain` | the rules, as pure functions and plain types | I/O, a client, the clock read directly, HTTP, Kubernetes, NATS, a CRD type |
| `contract` | the plain data and the interface another module may use | a live object, a client, a store, a channel |
| composition | the module's root package: it builds the layers and returns the contract | logic |

**The kernel** (`internal/kernel/`) is what every module shares and has no module's meaning. **The foundation** (`internal/foundation/`) is generic mechanics with no domain at all.

#### Rules every author keeps

1. **A module is reached through its contract only.** Another module's trigger, handler, store and domain are private.
2. **Modules talk through the command and query processors.** A handler of one module sends a command or runs a query that another module registered, and imports nothing from it but the contract types.
3. **A rule lives in the domain.** A trigger or a handler that needs a decision calls a domain function, and a new decision is a new domain function with its own test.
4. **A contract type is plain data.** A field that holds a client, a store or any other live object belongs in the layer that builds it.
5. **The storage edge is a state record or a CRD type.** It is mapped to a domain type in the `store` layer, and no layer above sees the record.
6. **A package that is not in the table fails the check.** Add it to `layering.json` in the same change, never to the baseline.

#### Skills and targets

| Name | Use it for |
|---|---|
| `manager-layer-types` | which type a layer owns, and the mapping at each edge |
| `manager-module-contract` | what a module's contract holds, and how a module is extended |
| `go-branching-flow` | how a decision is laid out in a function |
| `make -C platform/manager layers` | the size and import checks, before you hand back |
| `make -C platform/manager test` | build, vet and the whole suite |
| `make -C platform/manager lint` | the Go gate on the lines you added |

#### The generated table

<!-- layering:begin platform/manager (generated from platform/manager/layering.json by .github/scripts/layering-rule.py, never hand-edited) -->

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

| Group | Packages | May import | Imported by |
|---|---|---|---|
| `kernel` | `internal/kernel/...` | `foundation` | all |
| `foundation` | `internal/foundation/...` | `kernel`, `crd` | impure |
| `crd` | `api/v1alpha1` | `kernel` | impure |
| `main` | `cmd/manager/...` | the `main` layer's row | main group only |
| `harness` | `test/...` | `*` | none |

#### The modules

| Module | Composition | Trigger | Handler | Store | Domain | Contract |
|---|---|---|---|---|---|---|
| `conversations` | `internal/conversations` | `internal/conversations/trigger/...` | `internal/conversations/handler/...` | `internal/conversations/store/...` | `internal/conversations/domain/...` | `internal/conversations/contract` |
| `runtimes` | `internal/runtimes` | `internal/runtimes/trigger/...` | `internal/runtimes/handler/...` | `internal/runtimes/store/...` | `internal/runtimes/domain/...` | `internal/runtimes/contract` |
| `signals` | `internal/signals` | `internal/signals/trigger/...` | `internal/signals/handler/...` | `internal/signals/store/...` | `internal/signals/domain/...` | `internal/signals/contract` |
| `channels` | `internal/channels` | `internal/channels/trigger/...` | `internal/channels/handler/...` | `internal/channels/store/...` | `internal/channels/domain/...` | `internal/channels/contract` |
| `coordination` | `internal/coordination` | `internal/coordination/trigger/...` | `internal/coordination/handler/...` | `internal/coordination/store/...` | `internal/coordination/domain/...` | `internal/coordination/contract` |
| `wiring` | `internal/wiring` | `internal/wiring/trigger/...` | `internal/wiring/handler/...` | `internal/wiring/store/...` | `internal/wiring/domain/...` | `internal/wiring/contract` |

<!-- layering:end platform/manager -->

**The import check and the review split the work.**

- `make layers` and the `layering` job fail an import that breaks the table. That failure is its own work item.
- The review judges what the check cannot: a rule inside a trigger, a handler holding a rule, a contract type holding a live object.

### The console backend

**The console backend is seven components in five layers, over one shared core.** The components are the five modules (`overview`, `queues`, `config`, `topology`, `conversations`, under `platform/console/modules/<id>/`) and the two adapters (`channel`, `signal`, under `platform/console/internal/`). Each has the manager's `contract`, `trigger`, `handler` and `domain`, and a `source` where the manager has a `store`. The BFF core (`internal/core`) is shared code, a group of the table and no component. A module's UI component (`modules/<id>/ui`) holds no Go and is outside the table.

**`platform/console/layering.json` is the one source.** It is in the manager's table format, and the table below is generated from it by the same script. Run the check with `python3 .github/scripts/layering-check.py --root platform/console`.

#### What differs from the manager

| Rule | Console backend |
|---|---|
| `source`, not `store` | The console backend owns no state. A `source` reads or calls an upstream system (the manager, Kubernetes, a metrics backend) through the one client the BFF core builds. Nothing is persisted, so no layer holds a record type |
| A trigger may import its handler | `trigger` imports `contract` and `handler`, where the manager's trigger imports only `contract` |
| The core is a group | `handler`, `trigger`, `source` and `composition` import `internal/core`. `domain` and `contract` do not |
| A component reaches another only through its `contract` | And only on an edge of the table's `edges`: `layering.json`'s `edges` is the authority: `overview` reaches `config`, `topology` and `channel` reach `conversations`, `conversations` reaches `signal`, and the two adapters never reach each other. A violation is reported as `component-edge`, with the file and the line |
| `main` is `cmd/...` | It reads configuration, opens the core and calls each enabled component's composition entry |

The rules above for the manager's layers, the contract, the domain and the table apply here with `source` for `store`. The skills `manager-layer-types`, `manager-module-contract` and `go-branching-flow` carry the practice for both roots.

#### The generated table

<!-- layering:begin platform/console (generated from platform/console/layering.json by .github/scripts/layering-rule.py, never hand-edited) -->

#### The layers

| Layer | Rank | Same module | Other modules | Foundation |
|---|---|---|---|---|
| `main` | 6 | none | `composition`, `trigger`, `contract` | yes |
| `composition` | 5 | `trigger`, `handler`, `source`, `domain`, `contract` | `contract` | yes |
| `trigger` | 4 | `handler`, `contract` | none | yes |
| `handler` | 3 | `domain`, `source`, `contract` | `contract` | yes |
| `source` | 2 | `domain`, `contract` | none | yes |
| `contract` | 1 | none | none | no |
| `domain` | 1 | `contract` | none | no |

#### What a layer may not import

| Scope | Prefixes |
|---|---|
| `domain` | `net/http`, `k8s.io/`, `sigs.k8s.io/` |
| `contract` | `net/http`, `k8s.io/`, `sigs.k8s.io/` |

#### Where each package sits

| Group | Packages | May import | Imported by |
|---|---|---|---|
| `main` | `cmd/...` | the `main` layer's row | main group only |
| `kernel` | `internal/kernel/...` | none | all |
| `core` | `internal/core/...` | `kernel` | impure |
| `webserve` | `internal/webserve/...` | `core` | main |

#### The modules

| Module | Composition | Trigger | Handler | Source | Domain | Contract |
|---|---|---|---|---|---|---|
| `overview` | `modules/overview` | `modules/overview/trigger/...` | `modules/overview/handler/...` | `modules/overview/source/...` | `modules/overview/domain/...` | `modules/overview/contract` |
| `queues` | `modules/queues` | `modules/queues/trigger/...` | `modules/queues/handler/...` | `modules/queues/source/...` | `modules/queues/domain/...` | `modules/queues/contract` |
| `config` | `modules/config` | `modules/config/trigger/...` | `modules/config/handler/...` | `modules/config/source/...` | `modules/config/domain/...` | `modules/config/contract` |
| `topology` | `modules/topology` | `modules/topology/trigger/...` | `modules/topology/handler/...` | `modules/topology/source/...` | `modules/topology/domain/...` | `modules/topology/contract` |
| `conversations` | `modules/conversations` | `modules/conversations/trigger/...` | `modules/conversations/handler/...` | `modules/conversations/source/...` | `modules/conversations/domain/...` | `modules/conversations/contract` |
| `channel` | `internal/channel` | `internal/channel/trigger/...` | `internal/channel/handler/...` | `internal/channel/source/...` | `internal/channel/domain/...` | `internal/channel/contract` |
| `signal` | `internal/signal` | `internal/signal/trigger/...` | `internal/signal/handler/...` | `internal/signal/source/...` | `internal/signal/domain/...` | `internal/signal/contract` |

#### Which module may import which module's contract

| Module | May import the contract of |
|---|---|
| `overview` | `config` |
| `queues` | none |
| `config` | none |
| `topology` | `conversations` |
| `conversations` | `signal` |
| `channel` | `conversations` |
| `signal` | none |

<!-- layering:end platform/console -->
