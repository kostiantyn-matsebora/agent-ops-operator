---
name: go-branching-flow
description: How to lay out decisions in a Go function so the happy path reads straight down and a decision lives in the domain. Use when writing or fixing a function with several branches, nested conditions or a long switch.
---

# Branching flow

Adapted from the Ardan Labs `service` branching-logic guidance. It complements `.claude/rules/go.md`, whose linters hold the numbers. It applies in both layered roots, `platform/manager/` and the console backend (`platform/console/`): a decision lives in the `domain` package of either.

## The shape

**The happy path runs down the left edge.** A guard returns early, and what is left is the main flow.

1. Validate and reject first, one guard per condition.
2. Do the work.
3. Return the result as the last statement.

## Where a decision lives

| Decision | Home |
|---|---|
| a business rule (may this conversation open, which runtime wins) | a pure function in the module's `domain` |
| a question about stored state (does the record exist) | the `store`, which reads a state record or a CRD type and answers with a domain value or a typed error |
| a door's own concern (is the body valid JSON, is the verb allowed on this route) | the `trigger` |

**A handler sequences, and does not decide.** If a handler has an `if` on business data, the condition is a domain function with a name.

## Patterns

- **Early return** over `else` after a return.
- **Table of cases** for a closed set of kinds, a map from the kind to a function. It replaces a long `switch` that grows by one case per feature.
- **Typed errors** from the domain, so the trigger maps each to a status and no layer parses a message.
- **A named predicate** (`isExpired(c, now)`) for a condition of three terms or more.
- **The clock and randomness arrive as arguments.** The domain never reads them itself.

## Limits that already bind

The linters set complexity 10, cognitive 12, nesting 4 and 60 lines (`.claude/rules/go.md`). A function that hits one is split by moving a decision into the domain, not by hiding branches in helpers.

## Checks before you finish

- No `else` follows a `return`.
- No business condition sits in a trigger or a handler.
- Each new decision has a domain test that does not need a store.
