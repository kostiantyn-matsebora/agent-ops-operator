import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { Timeline } from './Timeline'
import type { ActivityEvent, Message } from '../../../../api/types'
import { BUILTIN_ICONS } from '../../../../icons/builtin'

// EntityIcon (the signal avatar's new source-icon lookup) reads the
// vocabulary through `useVocabulary` — stubbed with no declared icons, same
// pattern `ConversationRow.test.tsx` already uses, so every kind here floors
// to its own default rather than needing a `QueryClientProvider`.
vi.mock('../../../../api/hooks', () => ({ useVocabulary: () => ({ data: { icons: {} } }) }))

function msg(id: string, kind: string, at: string, over: Partial<Message> = {}): Message {
  return { id, thread: 't', kind, text: `${id}-text`, at, ...over }
}

function ev(cursor: string, kind: string, runId: string, ts: string, over: Partial<ActivityEvent> = {}): ActivityEvent {
  return { cursor, kind, runId, ts, status: 'ok', ...over }
}

describe('ordering and folding (design D-G)', () => {
  it('interleaves messages and run events by time, folding a run to one line', () => {
    const messages = [
      msg('m1', 'signal', '2024-01-01T00:00:00Z'),
      msg('m2', 'agent', '2024-01-01T00:00:05Z'),
    ]
    const events = [
      ev('c1', 'run.dispatched', 'r1', '2024-01-01T00:00:01Z'),
      ev('c2', 'runtime.starting', 'r1', '2024-01-01T00:00:02Z'),
      ev('c3', 'run.completed', 'r1', '2024-01-01T00:00:04Z'),
    ]
    render(<Timeline messages={messages} events={events} presence={false} />)
    const timeline = screen.getByTestId('timeline')
    const text = timeline.textContent ?? ''
    // the signal, then the run's folded line, then the answer, in time order
    expect(text.indexOf('m1-text')).toBeLessThan(text.indexOf('run dispatched'))
    expect(text.indexOf('run dispatched')).toBeLessThan(text.indexOf('m2-text'))
    // folded to ONE line rather than three
    expect(screen.getByText('run dispatched · runtime starting · run completed')).toBeInTheDocument()
  })
})

describe('a coordinator root interleaves extraItems with its own messages by time (item 15)', () => {
  it('renders signal, reasoning-1, invoke-card, reasoning-2 in time order — one transcript, not a separate status log', () => {
    const messages = [
      msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure on node-3' }),
      msg('reason-1', 'agent', '2024-01-01T00:00:10Z', { text: 'Investigating node-3 for disk pressure causes' }),
      msg('reason-2', 'agent', '2024-01-01T00:00:50Z', { text: 'Node-3 disk pressure resolved after eviction' }),
    ]
    const extraItems = [
      { key: 'invoke-mid-1', at: Date.parse('2024-01-01T00:00:30Z'), node: <div>invoked diagnose</div> },
    ]
    render(<Timeline messages={messages} events={[]} presence={false} extraItems={extraItems} />)
    const timeline = screen.getByTestId('timeline')
    const text = timeline.textContent ?? ''
    expect(text.indexOf('Disk pressure on node-3')).toBeLessThan(text.indexOf('Investigating node-3'))
    expect(text.indexOf('Investigating node-3')).toBeLessThan(text.indexOf('invoked diagnose'))
    expect(text.indexOf('invoked diagnose')).toBeLessThan(text.indexOf('resolved after eviction'))
  })

  it('renders the signal as a real card — not raw JSON — and the reasoning turns as ordinary agent text', () => {
    const messages = [
      msg('sig-1', 'signal', '2024-01-01T00:00:00Z', {
        text: '📣 **Disk pressure**\n\n**Source** `node-3` · **Coordinator** `agentops-coordinator`',
        payload: '{"raw":"event document"}',
      }),
      msg('reason-1', 'agent', '2024-01-01T00:00:10Z', { text: 'Investigating node-3 for disk pressure causes' }),
    ]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    // The card's own fields render as text, never as a JSON blob on screen.
    expect(screen.getByText('Disk pressure')).toBeInTheDocument()
    expect(screen.queryByText(/"raw":"event document"/)).toBeNull()
    // The payload is foldable, not inline.
    expect(screen.getByText(/Payload/)).toBeInTheDocument()
    expect(screen.getByText('Investigating node-3 for disk pressure causes')).toBeInTheDocument()
  })
})

describe('a signal card draws severity where present (console-adapter spec)', () => {
  it('tints a critical severity with --ao-danger', () => {
    const messages = [msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure', severity: 'critical' })]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    const mark = screen.getByLabelText('severity: critical')
    expect(mark).toHaveTextContent('critical')
    expect(mark).toHaveStyle({ color: 'var(--ao-danger)' })
  })

  it('tints an error severity with --ao-danger, the same as critical', () => {
    const messages = [msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure', severity: 'error' })]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    expect(screen.getByLabelText('severity: error')).toHaveStyle({ color: 'var(--ao-danger)' })
  })

  it('tints a warning severity with --ao-warning', () => {
    const messages = [msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure', severity: 'warning' })]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    expect(screen.getByLabelText('severity: warning')).toHaveStyle({ color: 'var(--ao-warning)' })
  })

  it('tints an info severity with --ao-neutral', () => {
    const messages = [msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure', severity: 'info' })]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    expect(screen.getByLabelText('severity: info')).toHaveStyle({ color: 'var(--ao-neutral)' })
  })

  it('renders exactly as before when the signal carries no severity — no empty mark, no layout shift', () => {
    const messages = [msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure' })]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    expect(screen.queryByLabelText(/^severity:/)).toBeNull()
    expect(screen.getByText('Disk pressure')).toBeInTheDocument()
  })

  it('never draws a severity mark on a non-signal message, even if one were carried', () => {
    const messages = [msg('a1', 'agent', '2024-01-01T00:00:00Z', { text: 'the answer', severity: 'critical' })]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    expect(screen.queryByLabelText(/^severity:/)).toBeNull()
  })
})

describe('an ack is presence, never a bubble', () => {
  it('drops the ack from the transcript and shows the typing row instead', () => {
    const messages = [msg('m1', 'agent', '2024-01-01T00:00:00Z'), msg('m2', 'ack', '2024-01-01T00:00:01Z', { text: 'On it…' })]
    render(<Timeline messages={messages} events={[]} presence />)
    expect(screen.queryByText('m2-text')).toBeNull()
    expect(screen.queryByText('On it…')).toBeNull()
    expect(screen.getByTestId('typing')).toBeInTheDocument()
  })

  it('shows no typing row once the run is no longer inflight', () => {
    const messages = [msg('m1', 'agent', '2024-01-01T00:00:00Z')]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    expect(screen.queryByTestId('typing')).toBeNull()
  })
})

describe('a manager-origin input (coordinator-move-per-turn)', () => {
  it('is attributed to the manager, not labelled as a signal from a source', () => {
    const messages = [
      msg('m1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure on node-3' }),
      msg('m2', 'agent', '2024-01-01T00:01:00Z'),
      msg('m3', 'signal', '2024-01-01T00:02:00Z', { sender: 'manager', text: 'You ended a turn without a move.' }),
    ]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    // the opening signal keeps its label; the manager's card wears the manager's name
    expect(screen.getByText('signal')).toBeInTheDocument()
    expect(screen.getByText('manager')).toBeInTheDocument()
    expect(screen.getByText('You ended a turn without a move.')).toBeInTheDocument()
    // its text reads inline — nothing is folded behind a payload control
    expect(screen.queryByText('Payload')).toBeNull()
  })
})

describe('the new-messages divider', () => {
  it('sits above the first message after the watermark', () => {
    const messages = [
      msg('m1', 'agent', '2024-01-01T00:00:00Z'),
      msg('m2', 'relay', '2024-01-01T00:01:00Z', { sender: 'oncall' }),
      msg('m3', 'agent', '2024-01-01T00:02:00Z'),
    ]
    render(<Timeline messages={messages} events={[]} presence={false} readAt="2024-01-01T00:00:30Z" />)
    expect(screen.getByText('New messages')).toBeInTheDocument()
    // m1 (before the watermark) has no divider above it; m2 does.
    const timeline = screen.getByTestId('timeline')
    const text = timeline.textContent ?? ''
    expect(text.indexOf('New messages')).toBeGreaterThan(text.indexOf('m1-text'))
    expect(text.indexOf('New messages')).toBeLessThan(text.indexOf('m2-text'))
  })

  it('never places a divider when every message is already read', () => {
    const messages = [msg('m1', 'agent', '2024-01-01T00:00:00Z')]
    render(<Timeline messages={messages} events={[]} presence={false} readAt="2024-01-01T00:05:00Z" />)
    expect(screen.queryByText('New messages')).toBeNull()
  })
})

describe('autoscroll follows only at the bottom', () => {
  it('does not move while scrolled up, and the pill names how many arrived', () => {
    const messages = [msg('m1', 'agent', '2024-01-01T00:00:00Z')]
    const { rerender } = render(<Timeline messages={messages} events={[]} presence={false} />)
    const el = screen.getByTestId('timeline')
    Object.defineProperty(el, 'scrollHeight', { value: 1000, configurable: true })
    Object.defineProperty(el, 'clientHeight', { value: 300, configurable: true })
    Object.defineProperty(el, 'scrollTop', { value: 100, writable: true, configurable: true })
    fireEvent.scroll(el)

    rerender(
      <Timeline
        messages={[...messages, msg('m2', 'agent', '2024-01-01T00:01:00Z')]}
        events={[]}
        presence={false}
      />,
    )
    expect(el.scrollTop).toBe(100)
    expect(screen.getByTestId('jump-pill')).toHaveTextContent('1 new message')
  })

  it('jumping scrolls to the end and clears the pill', () => {
    const messages = [msg('m1', 'agent', '2024-01-01T00:00:00Z')]
    const { rerender } = render(<Timeline messages={messages} events={[]} presence={false} />)
    const el = screen.getByTestId('timeline')
    Object.defineProperty(el, 'scrollHeight', { value: 1000, configurable: true })
    Object.defineProperty(el, 'clientHeight', { value: 300, configurable: true })
    Object.defineProperty(el, 'scrollTop', { value: 100, writable: true, configurable: true })
    fireEvent.scroll(el)
    rerender(
      <Timeline
        messages={[...messages, msg('m2', 'agent', '2024-01-01T00:01:00Z')]}
        events={[]}
        presence={false}
      />,
    )
    fireEvent.click(screen.getByTestId('jump-pill'))
    expect(el.scrollTop).toBe(1000)
    expect(screen.queryByTestId('jump-pill')).toBeNull()
  })
})

describe('an activity gap', () => {
  it('is marked rather than shown as adjacent', () => {
    render(<Timeline messages={[]} events={[]} presence={false} activityGap />)
    expect(screen.getByText(/not recorded/)).toBeInTheDocument()
  })
})

describe('a folded run can be expanded back out', () => {
  it('shows every event with its own latency, and collapses back to the summary', async () => {
    const events = [
      ev('c1', 'run.dispatched', 'r1', '2024-01-01T00:00:01Z', { latencyMs: 300 }),
      ev('c2', 'runtime.starting', 'r1', '2024-01-01T00:00:02Z'),
    ]
    render(<Timeline messages={[]} events={events} presence={false} />)
    const expandButton = screen.getByText('2 events')
    fireEvent.click(expandButton)
    expect(screen.getByText('run dispatched')).toBeInTheDocument()
    expect(screen.getByText('(0.3s)')).toBeInTheDocument()
    expect(screen.getByText('runtime starting')).toBeInTheDocument()
    expect(screen.queryByText('run dispatched · runtime starting')).toBeNull()
    fireEvent.click(screen.getByText('collapse'))
    expect(screen.getByText('run dispatched · runtime starting')).toBeInTheDocument()
  })

  it('offers no expand toggle for a run folding only one event', () => {
    const events = [ev('c1', 'run.dispatched', 'r1', '2024-01-01T00:00:01Z')]
    render(<Timeline messages={[]} events={events} presence={false} />)
    expect(screen.queryByText(/events$/)).toBeNull()
  })
})

describe('a message\'s choices render with it, latest interactive, older degraded (B2)', () => {
  it('renders the latest message\'s choices as real buttons, calling onChoiceSelect', () => {
    const onChoiceSelect = vi.fn()
    const messages = [
      msg('m1', 'agent', '2024-01-01T00:00:00Z', { text: 'Approve the restart?', choices: [{ command: '/approve', label: 'Approve' }] }),
    ]
    render(<Timeline messages={messages} events={[]} presence={false} onChoiceSelect={onChoiceSelect} />)
    screen.getByText('Approve').click()
    expect(onChoiceSelect).toHaveBeenCalledWith('/approve ')
  })

  it('degrades an OLDER message\'s choices to a plain, non-interactive list', () => {
    const onChoiceSelect = vi.fn()
    const messages = [
      msg('m1', 'agent', '2024-01-01T00:00:00Z', { text: 'Approve the restart?', choices: [{ command: '/approve', label: 'Approve' }] }),
      msg('m2', 'agent', '2024-01-01T00:01:00Z', { text: 'Approve the follow-up?', choices: [{ command: '/approve-2', label: 'Approve follow-up' }] }),
    ]
    render(<Timeline messages={messages} events={[]} presence={false} onChoiceSelect={onChoiceSelect} />)
    // The older message's choice shows, but as plain text — no button role,
    // and clicking it (there is nothing to click) never calls back.
    const stale = screen.getByText('Approve')
    expect(stale.closest('button')).toBeNull()
    const list = screen.getByLabelText('offered choices (no longer actionable)')
    expect(list).toContainElement(stale)
    // The latest message's own choice is still a real, clickable button.
    screen.getByText('Approve follow-up').click()
    expect(onChoiceSelect).toHaveBeenCalledWith('/approve-2 ')
    expect(onChoiceSelect).not.toHaveBeenCalledWith('/approve ')
  })

  it('never renders a choice as interactive with no onChoiceSelect wired — a read-only transcript', () => {
    const messages = [
      msg('m1', 'agent', '2024-01-01T00:00:00Z', { text: 'Approve the restart?', choices: [{ command: '/approve', label: 'Approve' }] }),
    ]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    expect(screen.getByText('Approve').closest('button')).toBeNull()
    expect(screen.getByLabelText('offered choices (no longer actionable)')).toBeInTheDocument()
  })
})

describe('a signal\'s avatar draws its source\'s own resolved icon (item 1)', () => {
  it('draws the conversation\'s source icon, not the generic alert glyph, when a source is named', () => {
    const messages = [msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure' })]
    render(<Timeline messages={messages} events={[]} presence={false} source="node-watcher" />)
    const avatarPath = document.querySelector('article svg path')
    expect(avatarPath?.getAttribute('d')).toBe(BUILTIN_ICONS['signal-source'])
    expect(avatarPath?.getAttribute('d')).not.toBe(BUILTIN_ICONS.alert)
  })

  it('falls back to the generic alert glyph when the conversation names no source at all', () => {
    const messages = [msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure' })]
    render(<Timeline messages={messages} events={[]} presence={false} />)
    const avatarPath = document.querySelector('article svg path')
    expect(avatarPath?.getAttribute('d')).toBe(BUILTIN_ICONS.alert)
  })

  it('keeps the severity tint exactly as before — only the glyph inside changes', () => {
    const messages = [msg('sig-1', 'signal', '2024-01-01T00:00:00Z', { text: 'Disk pressure', severity: 'critical' })]
    render(<Timeline messages={messages} events={[]} presence={false} source="node-watcher" />)
    const avatar = document.querySelector('article span[aria-hidden]')
    expect(avatar).toHaveStyle({ color: 'var(--ao-danger)' })
    expect(avatar?.getAttribute('style')).toContain('border: 1px solid var(--ao-danger)')
  })
})

describe('the typing row names the pipeline that is working', () => {
  it('shows "<pipeline> is working…" beside the typing dots when a pipeline name is given', () => {
    render(<Timeline messages={[]} events={[]} presence pipelineName="ha-control" />)
    expect(screen.getByText('ha-control')).toBeInTheDocument()
    expect(screen.getByText(/is working…/)).toBeInTheDocument()
  })

  it('shows only the typing dots with no pipeline name', () => {
    render(<Timeline messages={[]} events={[]} presence />)
    expect(screen.queryByText(/is working…/)).toBeNull()
    expect(screen.getByTestId('typing')).toBeInTheDocument()
  })
})
