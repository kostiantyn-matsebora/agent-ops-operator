import { describe, expect, it } from 'vitest'
import type { TraceEvent } from '@agentops/console-sdk/api/types'
import { buildTraceEntries } from './trace'

// Design D1: the live trace is its own model, never folded into
// `run.ts`'s `ActivityEvent`-driven `WorkingRun`. Design D4: a gap is
// detected from `seq` and marked, never repaired. The bounded-store
// eviction itself (task 4.4) is pinned in the SDK
// (`@agentops/console-sdk/api/trace.test.ts`), which is where that store
// lives (console-modules rule e: "state and data go through the SDK") —
// this file is only what the raw events MEAN once read out of it.

const ev = (over: Partial<TraceEvent>): TraceEvent => ({
  convo: 'conv-1', runId: 'r1', seq: 1, kind: 'thinking', ...over,
})

describe('buildTraceEntries', () => {
  it('merges consecutive thinking deltas into one streaming block', () => {
    const entries = buildTraceEntries([
      ev({ seq: 1, kind: 'thinking', text: 'The cache ' }),
      ev({ seq: 2, kind: 'thinking', text: 'setting moved.' }),
    ])
    expect(entries).toEqual([{ kind: 'thinking', text: 'The cache setting moved.', streaming: true }])
  })

  it('closes the open thinking block once a tool interrupts it, and opens the tool as its own card', () => {
    const entries = buildTraceEntries([
      ev({ seq: 1, kind: 'thinking', text: 'Checking.' }),
      ev({
        seq: 2, kind: 'tool.start', toolCallId: 't1', tool: 'bash', arguments: 'kubectl get pods',
      }),
    ])
    expect(entries).toEqual([
      { kind: 'thinking', text: 'Checking.', streaming: false },
      {
        kind: 'tool', toolCallId: 't1', tool: 'bash', args: 'kubectl get pods', output: [], running: true, truncated: false,
      },
    ])
  })

  it('accumulates tool.update output lines in order, and tool.end closes the card with its outcome', () => {
    const entries = buildTraceEntries([
      ev({ seq: 1, kind: 'tool.start', toolCallId: 't1', tool: 'bash', arguments: 'ls' }),
      ev({ seq: 2, kind: 'tool.update', toolCallId: 't1', output: 'a.txt' }),
      ev({ seq: 3, kind: 'tool.update', toolCallId: 't1', output: 'b.txt' }),
      ev({
        seq: 4, kind: 'tool.end', toolCallId: 't1', success: true,
      }),
    ])
    expect(entries).toHaveLength(1)
    const tool = entries[0]
    expect(tool).toMatchObject({
      kind: 'tool', output: ['a.txt', 'b.txt'], running: false, success: true,
    })
  })

  it('marks a failed tool.end distinctly from a successful one', () => {
    const entries = buildTraceEntries([
      ev({ seq: 1, kind: 'tool.start', toolCallId: 't1', tool: 'read' }),
      ev({ seq: 2, kind: 'tool.end', toolCallId: 't1', success: false }),
    ])
    expect(entries[0]).toMatchObject({ running: false, success: false })
  })

  it('drops a tool.update/tool.end with no matching tool.start rather than drawing an orphan card', () => {
    const entries = buildTraceEntries([
      ev({ seq: 1, kind: 'tool.update', toolCallId: 'ghost', output: 'x' }),
      ev({ seq: 2, kind: 'tool.end', toolCallId: 'ghost', success: true }),
    ])
    expect(entries).toEqual([])
  })

  it('switches cleanly from thinking to text to a new thinking block', () => {
    const entries = buildTraceEntries([
      ev({ seq: 1, kind: 'thinking', text: 'thinking one' }),
      ev({ seq: 2, kind: 'text', text: 'the answer' }),
      ev({ seq: 3, kind: 'thinking', text: 'thinking two' }),
    ])
    expect(entries).toEqual([
      { kind: 'thinking', text: 'thinking one', streaming: false },
      { kind: 'text', text: 'the answer', streaming: false },
      { kind: 'thinking', text: 'thinking two', streaming: true },
    ])
  })

  it('marks a seq jump as a gap, never repairing it, and never stitching the far side onto the near side', () => {
    const entries = buildTraceEntries([
      ev({ seq: 1, kind: 'thinking', text: 'a' }),
      ev({ seq: 5, kind: 'thinking', text: 'b' }),
    ])
    expect(entries[0]).toMatchObject({ kind: 'thinking', text: 'a' })
    expect(entries[1]).toEqual({ kind: 'gap' })
    expect(entries[2]).toMatchObject({ kind: 'thinking', text: 'b' })
  })

  it('marks a gap at the very start when the first event seen is not seq 1 — a reconnect mid-run, or a locally evicted prefix', () => {
    const entries = buildTraceEntries([ev({ seq: 47, kind: 'text', text: 'already in flight' })])
    expect(entries[0]).toEqual({ kind: 'gap' })
    expect(entries[1]).toMatchObject({ kind: 'text', text: 'already in flight' })
  })

  it('finds no gap at all in an unbroken seq run', () => {
    const entries = buildTraceEntries([
      ev({ seq: 1, kind: 'thinking', text: 'a' }),
      ev({ seq: 2, kind: 'thinking', text: 'b' }),
    ])
    expect(entries.some((e) => e.kind === 'gap')).toBe(false)
  })
})
