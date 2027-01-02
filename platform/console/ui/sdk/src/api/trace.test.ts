import { describe, expect, it } from 'vitest'
import type { TraceEvent } from './types'
import { MAX_TRACE_EVENTS_PER_RUN, MAX_TRACE_RUNS_HELD, boundedAppend, ingestTraceBatch } from './trace'

// Task 4.4: the per-tab trace store is bounded two ways — the oldest events
// of one run drop once that run alone gets too chatty, and the oldest RUN
// drops entirely once the tab is tracking too many at once (design D10).
// Both are pure functions of their inputs, so eviction needs no timers, no
// SSE and no Zustand subscription to prove.

const ev = (over: Partial<TraceEvent>): TraceEvent => ({
  convo: 'conv-1', runId: 'r1', seq: 1, kind: 'thinking', ...over,
})

describe('boundedAppend', () => {
  it('keeps everything under the cap', () => {
    expect(boundedAppend([1, 2], [3], 5)).toEqual([1, 2, 3])
  })

  it('drops the OLDEST entries once the cap is hit, keeping the most recent', () => {
    const existing = Array.from({ length: 10 }, (_, i) => i)
    expect(boundedAppend(existing, [10], 5)).toEqual([6, 7, 8, 9, 10])
  })

  it('drops from the front for a cap of one, keeping only the newest', () => {
    expect(boundedAppend(['old'], ['new'], 1)).toEqual(['new'])
  })

  it('trims an incoming batch larger than the cap to its own newest tail', () => {
    expect(boundedAppend([], [1, 2, 3, 4, 5], 2)).toEqual([4, 5])
  })
})

describe('ingestTraceBatch: one chatty run', () => {
  it('bounds it at MAX_TRACE_EVENTS_PER_RUN, dropping its own oldest events first', () => {
    let state = { runs: new Map(), order: [] } as Parameters<typeof ingestTraceBatch>[0]
    const total = MAX_TRACE_EVENTS_PER_RUN + 50
    for (let i = 1; i <= total; i++) {
      state = ingestTraceBatch(state, [ev({ seq: i, text: `t${i}` })])
    }
    const kept = state.runs.get('r1')!
    expect(kept).toHaveLength(MAX_TRACE_EVENTS_PER_RUN)
    // The oldest 50 are gone — the first one kept is event 51.
    expect(kept[0].seq).toBe(51)
    expect(kept[kept.length - 1].seq).toBe(total)
  })
})

describe('ingestTraceBatch: many runs', () => {
  it('evicts the OLDEST run entirely once MAX_TRACE_RUNS_HELD is exceeded', () => {
    let state = { runs: new Map(), order: [] } as Parameters<typeof ingestTraceBatch>[0]
    const runCount = MAX_TRACE_RUNS_HELD + 3
    for (let i = 1; i <= runCount; i++) {
      state = ingestTraceBatch(state, [ev({ runId: `r${i}`, seq: 1 })])
    }
    expect(state.order).toHaveLength(MAX_TRACE_RUNS_HELD)
    expect(state.runs.has('r1')).toBe(false)
    expect(state.runs.has('r2')).toBe(false)
    expect(state.runs.has('r3')).toBe(false)
    expect(state.runs.has('r4')).toBe(true)
    expect(state.runs.has(`r${runCount}`)).toBe(true)
  })

  it('leaves an unrelated run\'s array untouched by reference, so an unaffected subscriber never re-renders', () => {
    let state = { runs: new Map(), order: [] } as Parameters<typeof ingestTraceBatch>[0]
    state = ingestTraceBatch(state, [ev({ runId: 'r1', seq: 1 })])
    const before = state.runs.get('r1')
    state = ingestTraceBatch(state, [ev({ runId: 'r2', seq: 1 })])
    expect(state.runs.get('r1')).toBe(before)
  })

  it('ignores an empty batch, returning the SAME state object', () => {
    const state = { runs: new Map(), order: [] } as Parameters<typeof ingestTraceBatch>[0]
    expect(ingestTraceBatch(state, [])).toBe(state)
  })
})
