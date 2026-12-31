import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ToolEntry, TraceEntry } from '../model/trace'
import { TRACE_TESTID, TraceControls, TraceStream } from './Trace'

// Ported composition (task 4.2): thinking/tool/text in arrival order, a
// tool's collapsed preview and its expand/collapse toggle, hide-thinking's
// collapse-to-label, and the level switch's effect on what is drawn —
// "everything is sent, the switch only filters this view" (design D9).

const thinking = (text: string, streaming = true): TraceEntry => ({ kind: 'thinking', text, streaming })
const say = (text: string, streaming = true): TraceEntry => ({ kind: 'text', text, streaming })
const tool = (over: Partial<ToolEntry> = {}): TraceEntry => ({
  kind: 'tool', toolCallId: 't1', tool: 'bash', args: 'kubectl get pods', output: [], running: true, truncated: false, ...over,
})

describe('TraceStream', () => {
  it('draws nothing at level off, even with entries to show', () => {
    render(<TraceStream entries={[thinking('a')]} level="off" hideThinking={false} />)
    expect(screen.queryByTestId(TRACE_TESTID)).toBeNull()
  })

  it('draws nothing when there is nothing to show', () => {
    render(<TraceStream entries={[]} level="full" hideThinking={false} />)
    expect(screen.queryByTestId(TRACE_TESTID)).toBeNull()
  })

  it('at level tools, drops thinking and text but keeps the tool card', () => {
    render(<TraceStream entries={[thinking('a'), say('b'), tool()]} level="tools" hideThinking={false} />)
    expect(screen.queryByTestId('trace-thinking')).toBeNull()
    expect(screen.queryByTestId('trace-text')).toBeNull()
    expect(screen.getByTestId('trace-tool')).toBeInTheDocument()
  })

  it('at level full, draws everything in arrival order', () => {
    render(<TraceStream entries={[thinking('a'), tool(), say('b')]} level="full" hideThinking={false} />)
    const stream = screen.getByTestId(TRACE_TESTID)
    const kinds = [...stream.children].map((c) => c.getAttribute('data-testid'))
    expect(kinds).toEqual(['trace-thinking', 'trace-tool', 'trace-text'])
  })

  it('draws a visible marker for a gap, never silently dropping it', () => {
    render(<TraceStream entries={[{ kind: 'gap' }]} level="full" hideThinking={false} />)
    expect(screen.getByTestId('trace-gap')).toBeInTheDocument()
  })
})

describe('the thinking block', () => {
  it('shows a trailing cursor only while still streaming', () => {
    const { rerender } = render(<TraceStream entries={[thinking('still going', true)]} level="full" hideThinking={false} />)
    expect(screen.getByTestId('trace-thinking').querySelector('.wk-trace-cursor, [class*="wk-trace-cursor"]')).not.toBeNull()
    rerender(<TraceStream entries={[thinking('still going', false)]} level="full" hideThinking={false} />)
    expect(screen.getByTestId('trace-thinking').querySelector('[aria-hidden="true"]')).toBeNull()
  })

  it('hide-thinking collapses the text away, keeping only the label', () => {
    render(<TraceStream entries={[thinking('a whole chain of reasoning')]} level="full" hideThinking />)
    const block = screen.getByTestId('trace-thinking')
    expect(within(block).queryByText('a whole chain of reasoning')).toBeNull()
    expect(block).toHaveClass(/hid/)
  })
})

describe('the tool card', () => {
  it('while running, shows only the LAST 4 lines and no expand control', () => {
    const lines = Array.from({ length: 6 }, (_, i) => `line ${i + 1}`)
    render(<TraceStream entries={[tool({ running: true, output: lines })]} level="full" hideThinking={false} />)
    const card = screen.getByTestId('trace-tool')
    expect(card).toHaveTextContent('line 3')
    expect(card).toHaveTextContent('line 6')
    expect(card).not.toHaveTextContent('line 1')
    expect(screen.queryByRole('button', { name: /more lines/ })).toBeNull()
    expect(card).toHaveTextContent('running…')
  })

  it('once done, collapses to the FIRST 4 lines with a toggle, and expand shows the rest', async () => {
    const lines = Array.from({ length: 6 }, (_, i) => `line ${i + 1}`)
    render(<TraceStream entries={[tool({ running: false, success: true, output: lines })]} level="full" hideThinking={false} />)
    const card = screen.getByTestId('trace-tool')
    expect(card).toHaveTextContent('line 1')
    expect(card).not.toHaveTextContent('line 6')
    expect(card).toHaveTextContent('done')

    await userEvent.click(screen.getByRole('button', { name: /2 more lines — expand/ }))
    expect(screen.getByTestId('trace-tool')).toHaveTextContent('line 6')
    await userEvent.click(screen.getByRole('button', { name: 'collapse' }))
    expect(screen.getByTestId('trace-tool')).not.toHaveTextContent('line 6')
  })

  it('marks a failed call distinctly, with its own status word', () => {
    render(<TraceStream entries={[tool({ running: false, success: false, output: ['boom'] })]} level="full" hideThinking={false} />)
    const card = screen.getByTestId('trace-tool')
    expect(card).toHaveAttribute('data-state', 'error')
    expect(card).toHaveTextContent('failed')
  })

  it('names a truncated call so nothing reads as the whole output', () => {
    render(<TraceStream entries={[tool({ running: false, success: true, truncated: true })]} level="full" hideThinking={false} />)
    expect(screen.getByTestId('trace-tool')).toHaveTextContent('truncated')
  })
})

describe('TraceControls', () => {
  it('calls back with the pressed level, and marks it pressed', async () => {
    const onLevel = vi.fn()
    render(<TraceControls level="full" onLevel={onLevel} hideThinking={false} onHideThinking={vi.fn()} />)
    expect(screen.getByRole('button', { name: 'Full' })).toHaveAttribute('aria-pressed', 'true')
    await userEvent.click(screen.getByRole('button', { name: 'Tools' }))
    expect(onLevel).toHaveBeenCalledWith('tools')
  })

  it('toggles hide-thinking by calling back with the opposite of its current value', async () => {
    const onHideThinking = vi.fn()
    render(<TraceControls level="full" onLevel={vi.fn()} hideThinking={false} onHideThinking={onHideThinking} />)
    const btn = screen.getByTestId('trace-hide-thinking')
    expect(btn).toHaveAttribute('aria-pressed', 'false')
    await userEvent.click(btn)
    expect(onHideThinking).toHaveBeenCalledWith(true)
  })
})
