---
name: manager-module-contract
description: What a manager module's contract holds, how another module reaches it, and how a module is extended without breaking that. Use when one module needs something from another, or when adding a capability to a module, in the manager or in the console backend.
---

# A module's contract

Adapted from the Ardan Labs `service` business-layer extensions. Where theirs wraps a relational core, a module here is backed by a **state record** or a **CRD type** in its `store` layer. That edge never appears in the contract.

Read `.claude/rules/layering.md` for the table and the modules of your root. The manager has six. The console backend has five modules and two adapter components.

**In the console backend** a component's upstream edge is its `source`, not a `store`, and a component may import another's `contract` only on an edge of the table's `edges` (`overview` to `config`, `topology` to `conversations`, `channel` to `conversations`, `conversations` to `signal`, the two adapters never to each other). A new edge is a line in `platform/console/layering.json`, in the change that needs it.

## What the contract holds

| Holds | Never holds |
|---|---|
| plain data types other modules read | a client, a store, a channel, a live object |
| the command and query types the module registers | a state record or a CRD type |
| a small interface where another module must call back | a type from the module's trigger or handler |

**The contract sits at the domain layer's rank.** It imports only the kernel and the foundation, and the check fails any HTTP, Kubernetes or CRD import in it.

## How another module reaches it

1. Import the other module's `contract` package and nothing else of it.
2. Send a command or run a query through the command and query processors. The module registered the handler, and the contract names the type.
3. Never reach into the other module's `store` or `domain` to save a call. Add the data to the contract instead.

## Extending a module

1. Add the behaviour in the domain first, as a pure function with its test.
2. Add a handler that loads state, calls the function and saves.
3. Register the handler in the module's composition package.
4. Add a trigger only if a new door is needed.
5. Add to the contract only what another module reads, and keep it plain data.

## Layering a cross-cutting concern

A concern that wraps a use case (an audit entry, a metric) is a decorator around the handler, built in the composition package. It is never an import from one module's handler into another's.

## Checks before you finish

- The contract has no field of a live type.
- Another module's import in your diff ends in `/contract`.
- `make -C platform/manager layers` and `make -C platform/manager test` pass, or in the console backend the import check with `--root platform/console` and `make -C platform/console test`.
