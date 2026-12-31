import { type ReactElement, useState } from 'react'
import type { TextEntry, ThinkingEntry, ToolEntry, TraceEntry } from '../model/trace'
import type { TraceLevel } from '../model/traceSettings'
import { cx } from '../styles'

// THE LIVE TRACE'S LOOK, ported from `openspec/changes/runtime-trace/mockup/
// runtime-trace.html`: a thinking block, a tool card and streamed text, in
// arrival order, above the "Working" status line — never replacing
// `WorkingCard` (`Entries.tsx`), which keeps owning elapsed time and the
// pinned status. This file owns only what a run SAID while it ran.
//
// Composition is the mockup's; colour is this console's — `--ao-*`/`--wk-*`
// tokens, never the mockup's own hex values (both themes, by construction).

/** A tool card's output preview, collapsed: the mockup's own rule (`card()`'s
 * `draw()`) — the LAST few lines while running (what just happened), the
 * FIRST few once done (the call's own opening), expandable only once done. */
const PREVIEW_LINES = 4

export const TRACE_TESTID = 'trace-stream'

function Cursor() {
  return <span className={cx('wk-trace-cursor')} aria-hidden="true" />
}

function ThinkingBlock({ entry, hideThinking }: Readonly<{ entry: ThinkingEntry; hideThinking: boolean }>): ReactElement {
  return (
    <div className={cx(`wk-think${hideThinking ? ' hid' : ''}`)} data-testid="trace-thinking">
      <span className={cx('lbl')}>thinking{hideThinking ? '…' : ''}</span>
      {!hideThinking && (
        <span>
          {entry.text}
          {entry.streaming && <Cursor />}
        </span>
      )}
    </div>
  )
}

function TextBlock({ entry }: Readonly<{ entry: TextEntry }>): ReactElement {
  return (
    <div className={cx('wk-say')} data-testid="trace-text">
      {entry.text}
      {entry.streaming && <Cursor />}
    </div>
  )
}

/** A tool's own status text. No duration: `TraceEvent` carries none — a run's
 * eventual duration is the FINISHED run's own fact (`RunDetails.tsx`,
 * `RunToolCall.durationMs`), not this live wire's. */
function toolStatus(entry: ToolEntry): string {
  if (entry.running) return 'running…'
  return entry.success === false ? 'failed' : 'done'
}

function ToolCard({ entry }: Readonly<{ entry: ToolEntry }>): ReactElement {
  const [open, setOpen] = useState(false)
  const lines = entry.output
  const shown = entry.running
    ? lines.slice(Math.max(0, lines.length - PREVIEW_LINES))
    : lines.slice(0, open ? lines.length : Math.min(lines.length, PREVIEW_LINES))
  const expandable = !entry.running && lines.length > PREVIEW_LINES
  const state = entry.running ? '' : entry.success === false ? ' err' : ' ok'
  return (
    <div
      className={cx(`wk-tool${state}`)}
      data-testid="trace-tool"
      data-tool={entry.tool}
      data-state={entry.running ? 'running' : entry.success === false ? 'error' : 'ok'}
    >
      <button type="button" className={cx('h')} aria-expanded={open} disabled={!expandable} onClick={() => setOpen((v) => !v)}>
        <span className={cx('n')}>{entry.tool || 'tool'}</span>
        <span className={cx('a')}>{entry.args}</span>
        <span className={cx('d')}>
          {toolStatus(entry)}
          {entry.truncated ? ' · truncated' : ''}
        </span>
      </button>
      {lines.length > 0 && <pre className={cx('out')}>{shown.join('\n')}</pre>}
      {expandable && (
        <button type="button" className={cx('more')} onClick={() => setOpen((v) => !v)}>
          {open ? 'collapse' : `… ${lines.length - PREVIEW_LINES} more lines — expand`}
        </button>
      )}
    </div>
  )
}

function GapNote(): ReactElement {
  return (
    <div className={cx('wk-trace-gap')} data-testid="trace-gap">
      Some trace events were missed here — the trace continues from the next one.
    </div>
  )
}

/**
 * The run's live trace, in arrival order. `level === 'off'` draws nothing at
 * all (the mockup's `#run.off`); `level === 'tools'` keeps the tool cards and
 * drops thinking and streamed text (`#run.tools`); `full` draws everything.
 * Design D9: every entry already arrived and is held — the level only
 * decides what THIS render shows, so switching back restores the rest.
 */
export function TraceStream({
  entries, level, hideThinking,
}: Readonly<{ entries: TraceEntry[]; level: TraceLevel; hideThinking: boolean }>): ReactElement | null {
  if (level === 'off') return null
  const visible = level === 'tools' ? entries.filter((e) => e.kind === 'tool' || e.kind === 'gap') : entries
  if (visible.length === 0) return null
  return (
    <div className={cx('wk-trace')} data-testid={TRACE_TESTID}>
      {visible.map((e, i) => {
        if (e.kind === 'gap') return <GapNote key={i} />
        if (e.kind === 'thinking') return <ThinkingBlock key={i} entry={e} hideThinking={hideThinking} />
        if (e.kind === 'text') return <TextBlock key={i} entry={e} />
        return <ToolCard key={e.toolCallId || i} entry={e} />
      })}
    </div>
  )
}

const LEVELS: { id: TraceLevel; label: string }[] = [
  { id: 'full', label: 'Full' },
  { id: 'tools', label: 'Tools' },
  { id: 'off', label: 'Off' },
]

/** The header's own controls: the level switch and the hide-thinking toggle (task 4.3). */
export function TraceControls({
  level, onLevel, hideThinking, onHideThinking,
}: Readonly<{
  level: TraceLevel
  onLevel: (level: TraceLevel) => void
  hideThinking: boolean
  onHideThinking: (hide: boolean) => void
}>): ReactElement {
  return (
    <span className={cx('wk-trace-controls')}>
      <span className="wk-seg" role="group" aria-label="Trace detail" data-testid="trace-level">
        {LEVELS.map((l) => (
          <button key={l.id} type="button" aria-pressed={level === l.id} onClick={() => onLevel(l.id)}>
            {l.label}
          </button>
        ))}
      </span>
      <button
        type="button"
        className="wk-btn"
        aria-pressed={hideThinking}
        data-testid="trace-hide-thinking"
        onClick={() => onHideThinking(!hideThinking)}
      >
        Hide thinking
      </button>
    </span>
  )
}
