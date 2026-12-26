---
name: manager-layer-types
description: Which Go type each layer of the manager owns, and how a value is mapped at each edge. Use when adding or changing a type in `platform/manager/` or in the console backend (`platform/console/`), or when a type is about to cross a layer.
---

# Types of the layers (the manager and the console backend)

Adapted from the Ardan Labs `service` layering. Their storage edge is a relational one. Ours is a **state record** and a **CRD type**.

Read `.claude/rules/layering.md` for the layers and `platform/manager/layering.json` or `platform/console/layering.json` for the table of the root you are in.

**The console backend has no `store`.** It owns no state, so its storage-edge layer is `source`: it reads or calls an upstream system (the manager, Kubernetes) and maps what it gets into the domain's type, by the same rule as below. The wire type of a `source` is the upstream's, and it never leaves the `source`.

## One rule

**A type belongs to one layer and never leaves it.** A value crosses a layer boundary by being mapped into the next layer's own type, in the layer that knows both.

## The types

| Layer | Owns | Example shape |
|---|---|---|
| `trigger` | the wire type: a request body, a response body, a controller request | `type startRequest struct{ ... }` with JSON tags |
| `handler` | nothing of its own, it works in domain types and the contract's | a function taking a command, returning a result |
| `store` | the storage edge: a state record (`internal/foundation/state`'s `Collection[T]` record types) and a CRD type (`api/v1alpha1`) | the record type and its mapper |
| `domain` | the module's entities and values, plain structs with no tags | `type Conversation struct{ ... }` |
| `contract` | the plain data other modules read, and the interface that carries it | a value type and a small interface |

## The storage edge

1. The `store` layer reads a state record or a CRD object.
2. It maps that into the domain type, in a function in the store package.
3. It returns the domain type. No layer above sees the record or the CRD type.
4. On the way back it maps the domain type into the record, and writes it.

**A domain package imports no CRD type and no Kubernetes type.** The check fails it, because the table denies `api/` and `k8s.io/` to the domain.

## Mapping

- Write the mapper as two plain functions, one per direction, next to the store.
- A mapper does no I/O and holds no decision.
- A field the domain does not need stays in the record.
- Test the mapper round trip once, in the store package.

## Checks before you finish

- The domain type has no JSON tag and no `metav1` field.
- No trigger type is passed to a handler. The trigger maps it first.
- `make -C platform/manager layers` passes, or in the console backend `python3 .github/scripts/layering-check.py --root platform/console`.
