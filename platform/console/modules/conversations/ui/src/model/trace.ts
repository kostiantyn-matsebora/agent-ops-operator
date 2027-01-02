import { useMemo } from 'react'
import { useTraceEvents } from '@agentops/console-sdk/api/trace'
import type { TraceEvent } from '@agentops/console-sdk/api/types'

// THE LIVE TRACE'S MEANING: thinking/tool-call/text deltas as a run happens,
// turned into one ordered list of blocks to draw.
//
// Design D1 (runtime-trace): a path of its own, never folded into
// `../model/run.ts`'s `WorkingRun` — that model stays driven by
// `ActivityEvent[]` exactly as it is today. `WorkingRun` is still what says
// elapsed time and whether a run is in flight at all; this file is only the
// CONTENT a run produces while it is.
//
// The bounded, per-tab STORE this reads lives in the SDK
// (`@agentops/console-sdk/api/trace`) — a module keeps no store of its own
// (console-modules rule e: "state and data go through the SDK"). This file
// holds no state at all; it is a pure transform plus one hook that reads the
// SDK's store and reshapes what it returns.
//
// Design D10: nothing here survives a reload — there is no resync, no
// replay, and a reconnect's first event for an already-running run simply
// arrives with a `seq` that is not `lastSeq + 1`, which `buildTraceEntries`
// below reads as a gap exactly like a dropped one (design D4): detected,
// marked, never repaired.

export interface ThinkingEntry {
  kind: 'thinking'
  text: string
  /** Still arriving — draw the trailing cursor while true. */
  streaming: boolean
}

export interface TextEntry {
  kind: 'text'
  text: string
  streaming: boolean
}

export interface ToolEntry {
  kind: 'tool'
  toolCallId: string
  tool: string
  args: string
  /** One array entry per `tool.update`/`tool.end` chunk — a line each, in arrival order. */
  output: string[]
  /** No `tool.end` seen yet. */
  running: boolean
  /** Set once `tool.end` lands; absent while running. */
  success?: boolean
  truncated: boolean
}

export interface GapEntry {
  kind: 'gap'
}

export type TraceEntry = ThinkingEntry | TextEntry | ToolEntry | GapEntry

/**
 * The raw, per-run trace events as one ordered list to draw: consecutive
 * `thinking`/`text` deltas of the same kind merge into the block they
 * continue (closed the moment a different kind interrupts it — a tool call,
 * the other of the two, or a gap), a tool's start/update/end become one
 * card that tracks its own state keyed by `toolCallId`, and a `seq` that is
 * not exactly one more than the last becomes a visible, un-repaired `gap`
 * (design D4) — including the very first event, when it is not `seq: 1`:
 * that is what a reconnect mid-run or a locally evicted prefix both look
 * like, and both deserve the same mark.
 */
export function buildTraceEntries(events: readonly TraceEvent[]): TraceEntry[] {
  const entries: TraceEntry[] = []
  const tools = new Map<string, ToolEntry>()
  let open: ThinkingEntry | TextEntry | undefined
  let lastSeq = 0

  const closeOpen = () => {
    if (open) open.streaming = false
    open = undefined
  }

  for (const e of events) {
    if (e.seq !== lastSeq + 1) {
      entries.push({ kind: 'gap' })
      // Whatever was missed could have been more of this same block — never
      // stitch the far side of a gap onto the near side as if it were
      // continuous.
      closeOpen()
    }
    lastSeq = e.seq

    if (e.kind === 'thinking' || e.kind === 'text') {
      if (open && open.kind === e.kind) {
        open.text += e.text ?? ''
      } else {
        closeOpen()
        const next: ThinkingEntry | TextEntry = { kind: e.kind, text: e.text ?? '', streaming: true }
        open = next
        entries.push(next)
      }
      continue
    }

    closeOpen()
    if (e.kind === 'tool.start') {
      const id = e.toolCallId ?? ''
      const t: ToolEntry = {
        kind: 'tool', toolCallId: id, tool: e.tool ?? '', args: e.arguments ?? '',
        output: [], running: true, truncated: Boolean(e.truncated),
      }
      tools.set(id, t)
      entries.push(t)
      continue
    }

    // tool.update / tool.end — an update or end with no matching start (the
    // start fell outside this run's retained window, locally evicted or
    // never received) has nothing to attach to and is dropped rather than
    // drawn as an orphan card.
    const t = tools.get(e.toolCallId ?? '')
    if (!t) continue
    if (e.output) t.output.push(e.output)
    if (e.truncated) t.truncated = true
    if (e.kind === 'tool.end') {
      t.running = false
      t.success = e.success
    }
  }
  return entries
}

/**
 * The live trace for one run, scoped to the conversation displaying it —
 * exactly as `eventsFor` scopes activity events in `@agentops/console-sdk/
 * api/stream`. `conversation` is matched defensively even though the SDK's
 * store keys on `runId` alone: the manager does not filter this stream by
 * conversation (`docs/contracts/channel-adapter.md`), so an adapter with
 * wide reach sees every conversation's events on one connection.
 */
export function useTraceEntries(conversation: string, runId: string | undefined): TraceEntry[] {
  const events = useTraceEvents(runId)
  return useMemo(() => {
    if (events.length === 0) return []
    const scoped = events.filter((e) => e.convo === conversation)
    return buildTraceEntries(scoped)
  }, [events, conversation])
}
