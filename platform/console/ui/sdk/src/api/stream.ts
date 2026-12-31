import { create } from 'zustand'
import { isConnected, onConnectionChange, subscribe } from '@agentops/console-sdk'
import { notifyManager, type QueryClient } from '@tanstack/react-query'
import { applyDeltas, applyMessage, invalidateDerived } from './apply'
import { ingestTraceBatch, useTraceStore } from './trace'
import type { ActivityEvent, ConversationDetail, ConversationSummary, DeltaEvent, Message, Queues, TraceEvent } from './types'

// ONE SSE connection into a Zustand store and the react-query cache.
//
// EVERY EVENT CARRIES ITS CONTENT, so an event is APPLIED rather than used as a
// signal to go and ask. A CR delta brings the changed object in the shapes the
// snapshots serve, a message brings the message, activity events and queue
// state travel whole. Nothing here bumps a counter that a query key reads —
// that mechanism is what made every change a cache miss, and a cache miss is a
// spinner where content used to be.
//
// Snapshots stay AUTHORITATIVE. A resync reloads everything, so a browser that
// misses events converges, and an applier that is ever wrong is corrected at
// the next reconnect rather than persisting.

/** The `conversation` stream event, as the conversations module serves it. */
interface ConversationStreamEvent {
  type: 'ADDED' | 'MODIFIED' | 'DELETED' | 'RESYNC'
  name?: string
  row?: ConversationSummary
  view?: Omit<ConversationDetail, 'transcript' | 'events'>
}

/** How many live events the store keeps for animation. */
const MAX_LIVE_EVENTS = 500

/**
 * The console-local event marking LOST HISTORY in the timeline.
 *
 * The manager's activity ring is in-memory and bounded, so history goes two
 * ways: the buffer wraps, or the manager restarts and starts counting again.
 * Either way the events either side of this marker are not consecutive, and a
 * timeline that shows them adjacent claims something false. It carries no
 * from/to, so it never animates an edge.
 */
export const ACTIVITY_GAP = 'activity.gap'

export interface StreamState {
  connected: boolean
  events: ActivityEvent[]
  cursor: string
  queues?: Queues
}

export const useStream = create<StreamState>(() => ({
  connected: false,
  events: [],
  cursor: '',
}))

/** Recent events touching one conversation, oldest first. */
export function eventsFor(conversation: string, events: ActivityEvent[]): ActivityEvent[] {
  return events.filter((e) => e.conversation === conversation)
}

let unsubscribe: (() => void) | undefined

/**
 * How long derived-view invalidations are gathered before they are issued, in ms.
 *
 * DELTAS ARRIVE IN BURSTS. Closing fifty conversations writes fifty statuses and
 * fifty deletions within a couple of seconds. The rows themselves are applied
 * one by one — that costs nothing and is what keeps the table live — but the
 * views the server DERIVES from many objects cannot be applied, and re-reading
 * the overview fifty times to learn one new count is a burst of requests for one
 * answer.
 *
 * The cost is bounded and known: a derived view can be a quarter second behind
 * the row that moved. Snapshots stay authoritative, so that is the same
 * staleness the design already accepts for a dropped event.
 */
const DERIVED_COALESCE_MS = 250

let pendingKinds: Set<string> | null = null
let coalesceTimer: ReturnType<typeof setTimeout> | undefined

/** flushDerived re-reads every derived view the window's kinds moved. */
function flushDerived(client: QueryClient) {
  coalesceTimer = undefined
  const kinds = pendingKinds
  pendingKinds = null
  if (!kinds || kinds.size === 0) return
  invalidateDerived(client, kinds)
}

/** noteDerived records that a kind moved. Exported for the coalescing test. */
export function noteDerived(client: QueryClient, kind: string) {
  if (!pendingKinds) pendingKinds = new Set()
  pendingKinds.add(kind)
  if (coalesceTimer === undefined) {
    coalesceTimer = setTimeout(() => flushDerived(client), DERIVED_COALESCE_MS)
  }
}

/**
 * How long stream events are gathered before they are applied, in ms.
 *
 * A busy install streams hundreds of changes a second. Applying each as its own
 * task puts a full render of the list behind every one, and a person clicking
 * meanwhile waits behind all of them — the console looks frozen although every
 * single change is cheap. Events are applied IN ORDER, but in one batch per
 * window, so the list renders once for the burst, not once per change.
 */
export const STREAM_BATCH_MS = 50

let queue: Array<() => void> = []
let pendingDeltas: DeltaEvent[] = []
let pendingActivity: ActivityEvent[] = []
let batchTimer: ReturnType<typeof setTimeout> | undefined
let liveClient: QueryClient | undefined

// ---- the trace stream ---------------------------------------------------
//
// A path of its own (runtime-trace design D1): never applied to the cache,
// never folded into `events` above, and read by no query. This file's whole
// job is to batch the raw events and fold them into `trace.ts`'s bounded
// store — what they MEAN (a thinking block, a tool card, a gap) is a model
// the conversations module builds over that store, not this file's.

let pendingTrace: TraceEvent[] = []
let traceTimer: ReturnType<typeof setTimeout> | undefined

function flushTrace() {
  traceTimer = undefined
  if (pendingTrace.length === 0) return
  const batch = pendingTrace
  pendingTrace = []
  useTraceStore.setState((s) => ingestTraceBatch(s, batch))
}

function enqueue(client: QueryClient, apply: () => void) {
  liveClient = client
  queue.push(apply)
  if (batchTimer === undefined) batchTimer = setTimeout(flushStream, STREAM_BATCH_MS)
}

/** Applies everything gathered so far, in arrival order. Exported for tests. */
export function flushStream() {
  if (batchTimer !== undefined) clearTimeout(batchTimer)
  batchTimer = undefined
  const work = queue
  const deltas = pendingDeltas
  const activity = pendingActivity
  queue = []
  pendingDeltas = []
  pendingActivity = []
  if (work.length === 0 && deltas.length === 0 && activity.length === 0) return
  const run = () => {
    if (deltas.length > 0) {
      applyDeltas(liveClient!, deltas)
      for (const kind of new Set(deltas.map((d) => d.kind))) noteDerived(liveClient!, kind)
    }
    for (const apply of work) apply()
    if (activity.length > 0) {
      useStream.setState((s) => {
        const last = activity[activity.length - 1]
        const newest = activity.reduce((c, e) => (e.cursor > c ? e.cursor : c), s.cursor)
        return { events: [...s.events, ...activity].slice(-MAX_LIVE_EVENTS), cursor: last ? newest : s.cursor }
      })
    }
  }
  if (liveClient) notifyManager.batch(run)
  else run()
}

/**
 * Connect the single stream. Idempotent: calling it twice keeps one connection,
 * because the console holds the channel op loop and every browser's SSE — a
 * second connection per tab would multiply both.
 *
 * The connection itself — one EventSource, the reconnect with backoff, the
 * connected flag — is the SDK's (`live.ts`), so a module that needs a live
 * update subscribes through the same one. What each event DOES to the cache is
 * this file's.
 */
export function connectStream(client: QueryClient): () => void {
  if (unsubscribe) return () => undefined
  const off = [
    onConnectionChange(() => useStream.setState({ connected: isConnected() })),
    ...wire(client),
  ]
  const stop = () => {
    unsubscribe = undefined
    for (const o of off) o()
  }
  unsubscribe = stop
  return () => {
    flushStream()
    if (coalesceTimer) clearTimeout(coalesceTimer)
    coalesceTimer = undefined
    pendingKinds = null
    if (traceTimer) clearTimeout(traceTimer)
    traceTimer = undefined
    pendingTrace = []
    stop()
    useStream.setState({ connected: false })
  }
}

/** Subscribe each event. Held for the connection's life, so a reconnect is whole. */
function wire(client: QueryClient): Array<() => void> {
  return [
    subscribe('resync', () => {
      // First connect and reconnect are the SAME path: both start with a resync,
      // so there is no "have I been here before" branch to get wrong.
      //
      // This is one of the four reasons a refetch still happens: the client has
      // provably missed events and cannot know which.
      void client.invalidateQueries()
    }),

    subscribe('delta', (data) => {
      // What one object cannot answer for — counts, graphs, cross-object findings
      // — is re-read on a stable key (noteDerived, at the flush), so the page
      // updates without blanking.
      liveClient = client
      pendingDeltas.push(data as DeltaEvent)
      if (batchTimer === undefined) batchTimer = setTimeout(flushStream, STREAM_BATCH_MS)
    }),

    // A Conversation change: the conversations module's own event, carrying the
    // row and the view. Applied through the same path a config delta takes.
    subscribe('conversation', (data) => {
      const ev = data as ConversationStreamEvent
      liveClient = client
      pendingDeltas.push({
        type: ev.type, kind: 'conversations', name: ev.name ?? '',
        conversationRow: ev.row, conversationView: ev.view,
      } as DeltaEvent)
      if (batchTimer === undefined) batchTimer = setTimeout(flushStream, STREAM_BATCH_MS)
    }),

    // The vocabulary moved: snapshots are authoritative, so it is re-read.
    subscribe('vocabulary', () => {
      void client.invalidateQueries({ queryKey: ['vocabulary'] })
    }),

    subscribe('activity', (data) => {
      const e = data as ActivityEvent
      // A gap carries no cursor — it is not a hop the manager sequenced; the cursor
      // only moves for events that have one (an empty one never sorts above a held one).
      liveClient = client
      pendingActivity.push(e)
      if (batchTimer === undefined) batchTimer = setTimeout(flushStream, STREAM_BATCH_MS)
      // The gap itself lives on the stream HEALTH, so that a browser opened after
      // the fact still sees it. Reloading is how a browser already open learns of
      // one without a second copy of the fact in this store — and it is a resync
      // in every sense: history the client provably missed.
      if (e.kind === ACTIVITY_GAP) void client.invalidateQueries()
    }),

    subscribe('queues', (data) => {
      useStream.setState({ queues: data as Queues })
    }),

    subscribe('message', (data) => {
      enqueue(client, () => applyMessage(client, data as Message))
    }),

    // The manager sends every trace event this adapter may see, for every
    // conversation at once (docs/contracts/channel-adapter.md: "No CRD field
    // gates it") — filtering to the conversation on screen is the reader's
    // job, done where the trace is drawn, not here.
    subscribe('trace', (data) => {
      pendingTrace.push(data as TraceEvent)
      if (traceTimer === undefined) traceTimer = setTimeout(flushTrace, STREAM_BATCH_MS)
    }),
  ]
}
