// THREE KINDS OF TRAFFIC, TOLD APART BY COLOUR AND SHAPE. A line and its marks
// say what kind of thing moves along it, so a signal arriving, a reply leaving
// and an agent working are never one picture. Shape carries it as well as
// colour, so it survives a reader who cannot tell the two apart.
//
// The lane is a property of the EDGE'S ENDS, never of the event: the same wire
// shows the same thing whichever hop crosses it.

export type Lane = 'signal' | 'channel' | 'agent'

const SIGNAL = new Set(['signaladapters', 'signalsources', 'signal-adapter', 'signal-source'])
const CHANNEL = new Set(['channels', 'channeladapters', 'channel', 'channel-adapter'])

function classOf(id: string): string {
  const i = id.indexOf('/')
  return i < 0 ? id : id.slice(0, i)
}

/** The lane an edge belongs to, from the classes at its two ends. */
export function laneOf(from: string, to: string): Lane {
  const a = classOf(from)
  const b = classOf(to)
  if (SIGNAL.has(a) || SIGNAL.has(b)) return 'signal'
  if (CHANNEL.has(a) || CHANNEL.has(b)) return 'channel'
  return 'agent'
}

/** The lane a hop with no edge (a pulse on one node) belongs to, from its kind. */
export function laneOfHop(kind: string): Lane {
  if (kind.startsWith('signal.')) return 'signal'
  if (kind.startsWith('channel.')) return 'channel'
  return 'agent'
}

export const LANE_COLOR: Record<Lane, string> = {
  signal: 'var(--ao-accent)',
  channel: 'var(--ao-brand)',
  agent: 'var(--ao-success)',
}

export const LANE_LABEL: Record<Lane, string> = {
  signal: 'Signal in',
  channel: 'Channel',
  agent: 'Agent work',
}

/** A mark's outline for a lane: a square, a dot or a triangle. Errors stay a diamond. */
export function lanePath(lane: Lane, x: number, y: number, r: number): string {
  if (lane === 'signal') return `M${x - r} ${y - r} h${2 * r} v${2 * r} h${-2 * r} Z`
  if (lane === 'agent') return `M${x} ${y - r - 1} L${x + r + 1} ${y + r} L${x - r - 1} ${y + r} Z`
  return `M${x - r} ${y} a${r} ${r} 0 1 0 ${2 * r} 0 a${r} ${r} 0 1 0 ${-2 * r} 0`
}

/**
 * The line's own colour. Signal and channel wires keep their lane colour while
 * idle, so a wire is recognisable before anything crosses it. A signal is
 * bursty, and a grey line between bursts reads as a dead one. Agent wiring
 * stays grey at rest, or the whole graph would be coloured.
 */
export function laneStroke(lane: Lane, tone: 'idle' | 'ok' | 'error' | 'unconfirmed'): string {
  if (tone === 'error') return 'var(--ao-danger)'
  if (tone === 'unconfirmed') return 'var(--ao-warning)'
  if (tone === 'ok' || lane !== 'agent') return LANE_COLOR[lane]
  return 'var(--ao-edge-idle)'
}

/** A signal wire is dash-dot, so it differs from a channel's line by shape too. */
export function laneDash(lane: Lane, dashed?: boolean): string | undefined {
  if (lane === 'signal') return '9 3 2 3'
  return dashed ? '3 4' : undefined
}
