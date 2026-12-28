import { useSyncExternalStore } from 'react'

// THE LIVE-UPDATE SUBSCRIPTION: one Server-Sent-Events connection to the console
// backend's `/api/stream`, however many subscribers there are.
//
// A module (or the shell) subscribes to an event NAME and gets the parsed JSON
// payload. The connection opens with the first subscriber and closes with the
// last, so a console no module listens to holds none.
//
// RECONNECTION IS OURS, not the browser's. EventSource retries a dropped
// connection by itself, but on an HTTP error — a 502 while the console pod
// rolls, a 401 once the session expires — it sets readyState to CLOSED and
// gives up PERMANENTLY. Nothing then reopens it, so a viewer could not tell
// "the link died" from "the system is idle" until a reload. Backoff, doubling
// from 1s to 30s, restarts at the first healthy connection.

export const STREAM_URL = '/api/stream'
const RETRY_MIN = 1_000
const RETRY_MAX = 30_000

type Handler = (data: unknown) => void

let source: EventSource | undefined
let retryTimer: ReturnType<typeof setTimeout> | undefined
let backoff = RETRY_MIN
let connected = false
const handlers = new Map<string, Set<Handler>>()
const wired = new WeakMap<EventSource, Set<string>>()
const statusListeners = new Set<() => void>()

function setConnected(v: boolean) {
  if (connected === v) return
  connected = v
  for (const l of [...statusListeners]) l()
}

function dispatch(event: string, ev: unknown) {
  const raw = (ev as MessageEvent).data as string
  let data: unknown
  try {
    data = JSON.parse(raw)
  } catch {
    return // a frame that is not JSON is not an event of ours
  }
  for (const h of [...(handlers.get(event) ?? [])]) h(data)
}

/** Listens for one event name on the open connection, once per connection. */
function wire(es: EventSource, event: string) {
  const done = wired.get(es) ?? new Set<string>()
  wired.set(es, done)
  if (done.has(event)) return
  done.add(event)
  es.addEventListener(event, (ev) => dispatch(event, ev))
}

function open() {
  retryTimer = undefined
  if (handlers.size === 0 && statusListeners.size === 0) return
  const es = new EventSource(STREAM_URL)
  source = es
  es.onopen = () => {
    backoff = RETRY_MIN // a healthy connection earns a fast first retry
    setConnected(true)
  }
  es.onerror = () => {
    setConnected(false)
    // Still CONNECTING means the browser is retrying by itself; leave it be.
    if (es.readyState !== EventSource.CLOSED) return
    es.close()
    source = undefined
    retryTimer = setTimeout(open, backoff)
    backoff = Math.min(backoff * 2, RETRY_MAX)
  }
  for (const event of handlers.keys()) wire(es, event)
}

function ensureOpen() {
  if (!source && retryTimer === undefined) open()
}

function closeIfIdle() {
  if (handlers.size > 0 || statusListeners.size > 0) return
  if (retryTimer) clearTimeout(retryTimer)
  retryTimer = undefined
  source?.close()
  source = undefined
  backoff = RETRY_MIN
  setConnected(false)
}

/**
 * Subscribes to one event. Returns the unsubscribe. A subscriber added while the
 * connection is already open gets events from then on, with no second connection.
 */
export function subscribe(event: string, handler: Handler): () => void {
  let set = handlers.get(event)
  if (!set) handlers.set(event, (set = new Set()))
  set.add(handler)
  if (source) wire(source, event)
  ensureOpen()
  return () => {
    const s = handlers.get(event)
    s?.delete(handler)
    if (s?.size === 0) handlers.delete(event)
    closeIfIdle()
  }
}

/** Whether the connection is up. */
export function isConnected(): boolean {
  return connected
}

/** Reports connection changes. Holds the connection open for its own lifetime. */
export function onConnectionChange(listener: () => void): () => void {
  statusListeners.add(listener)
  ensureOpen()
  return () => {
    statusListeners.delete(listener)
    closeIfIdle()
  }
}

/** Opens the connection for the caller's lifetime and reports whether it is up. */
export function useLiveConnection(): boolean {
  return useSyncExternalStore(onConnectionChange, isConnected, () => false)
}
