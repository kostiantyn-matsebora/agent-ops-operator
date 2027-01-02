import { create } from 'zustand'
import type { TraceEvent } from './types'

// THE BOUNDED, PER-TAB TRACE STORE (runtime-trace design D10): nothing here
// survives a reload, and nothing here is folded into `stream.ts`'s `events`
// — the trace is a path of its own, even in the browser (design D1).
//
// `stream.ts` is the only writer, fed straight off `GET /channel/trace/
// stream`. A module reads it through `useTraceEvents` below, never through a
// store of its own (console-modules rule e: "state and data go through the
// SDK"). What the raw events MEAN — a thinking block, a tool card, a gap —
// is a model the conversations module owns; this file only keeps the ones a
// tab has not yet discarded.

/**
 * How many raw events ONE run may hold before the oldest are dropped.
 *
 * `docs/contracts/runtime.md`'s D8 bounds only a single `POST /work/trace`
 * batch (256 KiB) — not a run's lifetime event count, and a long tool loop
 * can post many such batches over minutes. No bound for "events per run" is
 * named there, so this one is chosen here: 2000 is generous enough that
 * only an unusually long, chatty run (well past what a human is still
 * reading live) ever reaches it, and small enough that the worst case is a
 * few hundred KB of short strings held per run, in one tab.
 */
export const MAX_TRACE_EVENTS_PER_RUN = 2000

/**
 * How many runs the tab remembers at once (design D10: "oldest runs dropped
 * first"). A console window may hold a conversation's own run plus several
 * Coordinator members it caused, each tracing independently, across a whole
 * session — 20 is comfortably more concurrent/recent runs than one tab
 * plausibly watches, bounding memory without evicting the run someone is
 * actually looking at.
 */
export const MAX_TRACE_RUNS_HELD = 20

export interface TraceStoreState {
  /** `runId -> events`, each array oldest-first and capped at `MAX_TRACE_EVENTS_PER_RUN`. */
  runs: Map<string, TraceEvent[]>
  /** Insertion order of `runs`' keys, oldest first — what `MAX_TRACE_RUNS_HELD` evicts from. */
  order: string[]
}

export const useTraceStore = create<TraceStoreState>(() => ({ runs: new Map(), order: [] }))

/**
 * Appends `incoming` to `existing`, oldest-first, dropping from the FRONT
 * once `max` is exceeded — the oldest events of a run are what go, never the
 * newest. Exported bare so the eviction behaviour is testable with no store
 * and no subscription involved.
 */
export function boundedAppend<T>(existing: readonly T[], incoming: readonly T[], max: number): T[] {
  if (max <= 0) return []
  const joined = incoming.length >= max ? incoming.slice(incoming.length - max) : [...existing, ...incoming]
  return joined.length > max ? joined.slice(joined.length - max) : joined
}

/**
 * Folds one batch of trace events into the store, bounding each touched
 * run's own events and the number of runs held. A pure function of its
 * inputs, called from `stream.ts`'s flush — exported so the eviction rules
 * have a test with no timers and no SSE to arrange.
 */
export function ingestTraceBatch(state: TraceStoreState, batch: readonly TraceEvent[]): TraceStoreState {
  if (batch.length === 0) return state
  const runs = new Map(state.runs)
  let order = state.order
  for (const e of batch) {
    const existing = runs.get(e.runId)
    if (!existing) order = [...order, e.runId]
    runs.set(e.runId, boundedAppend(existing ?? [], [e], MAX_TRACE_EVENTS_PER_RUN))
  }
  while (order.length > MAX_TRACE_RUNS_HELD) {
    const oldest = order[0]
    order = order.slice(1)
    runs.delete(oldest)
  }
  return { runs, order }
}

const EMPTY_TRACE: readonly TraceEvent[] = []

/**
 * The raw trace events for one run, oldest first — empty for a run the
 * store never saw (no run yet, a reload, or the run itself since evicted).
 * Scoping to one conversation is the reader's job (`eventsFor`'s own
 * pattern, just below) — the manager does not filter this stream by
 * conversation (`docs/contracts/channel-adapter.md`).
 */
export function useTraceEvents(runId: string | undefined): readonly TraceEvent[] {
  return useTraceStore((s) => (runId ? (s.runs.get(runId) ?? EMPTY_TRACE) : EMPTY_TRACE))
}
