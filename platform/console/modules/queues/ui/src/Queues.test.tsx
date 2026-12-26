import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import type { Queues } from '@agentops/console-sdk/api/types'
import { BUILTIN_ICONS } from '@agentops/console-sdk/icons/builtin'
import { QueuesPage } from './Queues'

const state = vi.hoisted(() => ({ value: {} as { data?: unknown; isLoading?: boolean; error?: unknown } }))

vi.mock('./model/queues', async (orig) => ({
  ...(await orig<typeof import('./model/queues')>()),
  useQueuesPage: () => state.value,
}))
// Distinguishes a conversation row WITH a pipeline from one without, and
// from a pipeline mention itself — so a test can tell which `(kind, name,
// originator)` a call actually carried, the same pattern `PipelineName.
// test.tsx` uses.
vi.mock('@agentops/console-sdk/model/entityIcon', async (orig) => ({
  ...(await orig<typeof import('@agentops/console-sdk/model/entityIcon')>()),
  useEntityIcon:
    () =>
    (kind: string, _name?: string, originator?: { kind: string; name?: string }) => {
      if (kind === 'conversation') return originator ? 'aops:agent' : 'aops:conversation'
      return 'aops:pipeline'
    },
}))

function queues(over: Partial<Queues> = {}): Queues {
  return {
    capacity: { inUse: 2, max: 5, waiting: 1 },
    work: [
      { conversation: 'c-1', title: 'Fix the build', pipeline: 'ops', phase: 'Running', queued: 2, ageSeconds: 30, inflight: 'run-1', inflightAgeSeconds: 7200, stuck: 'runtime-hung' },
      { conversation: 'c-2', phase: 'Pending', queued: 1, ageSeconds: 90 },
    ],
    delivery: [
      { adapter: 'console', queued: 1, claimed: 1, oldestClaimedOpId: 'op-9', oldestClaimedAgeSeconds: 120, stuck: 'adapter-wedged' },
      { adapter: 'tg', queued: 2, claimed: 0, oldestQueuedOpId: 'op-3', oldestQueuedAgeSeconds: 10 },
      { adapter: 'idle', queued: 0, claimed: 0 },
    ],
    cooldowns: [{ source: 'cron', suppressed: 4, windowSeconds: 600 }],
    ...over,
  } as Queues
}

const page = (ui: React.ReactElement) => render(<MemoryRouter>{ui}</MemoryRouter>)

beforeEach(() => {
  state.value = { data: queues() }
})

describe('workspace QueuesPage', () => {
  it('draws every table, field, flag and link', () => {
    page(<QueuesPage />)
    expect(screen.getByRole('main', { name: 'Queues and capacity' })).toHaveClass('wk-pane', 'wk-page')
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Queues and capacity')
    expect(screen.getByRole('heading', { name: 'Work queue — Conversations 2/5 slots, 1 waiting' })).toBeInTheDocument()
    const work = within(screen.getByRole('table', { name: 'work queue' }))
    expect(work.getByRole('link', { name: 'Fix the build' })).toHaveAttribute('href', '/conversations/c-1')
    expect(work.getByRole('link', { name: 'c-2' })).toBeInTheDocument()
    expect(work.getByText('ops')).toBeInTheDocument()
    expect(work.getByText('2.0h')).toBeInTheDocument() // inflight age wins
    expect(work.getByText('2m')).toBeInTheDocument() // 90s waiting
    expect(work.getByText('runtime hung')).toBeInTheDocument()
    const delivery = within(screen.getByRole('table', { name: 'delivery queue' }))
    expect(delivery.getByRole('link', { name: 'console' })).toHaveAttribute('href', '/config/channeladapters/console')
    expect(delivery.getByText('op-9')).toBeInTheDocument()
    expect(delivery.getByText('claimed 2m')).toBeInTheDocument()
    expect(delivery.getByText('op-3')).toBeInTheDocument()
    expect(delivery.getByText('queued 10s')).toBeInTheDocument()
    expect(delivery.getByText('—')).toBeInTheDocument()
    expect(delivery.getByText('adapter wedged')).toBeInTheDocument()
    const cool = within(screen.getByRole('table', { name: 'cooldowns' }))
    expect(cool.getByRole('link', { name: 'cron' })).toHaveAttribute('href', '/config/signalsources/cron')
    expect(cool.getByText('4')).toBeInTheDocument()
    expect(cool.getByText('10m')).toBeInTheDocument()
  })

  it('states each empty queue and the unavailable delivery queue', () => {
    state.value = { data: queues({ work: [], delivery: [], cooldowns: [], error: 'manager down' }) }
    page(<QueuesPage />)
    expect(screen.getByText('Nothing is waiting')).toBeInTheDocument()
    expect(screen.getByText('No outstanding channel ops')).toBeInTheDocument()
    expect(screen.getByText('No signals are being suppressed')).toBeInTheDocument()
    expect(screen.getByText('Delivery queue unavailable')).toBeInTheDocument()
    expect(screen.getByText('manager down')).toBeInTheDocument()
  })

  it('has loading and error states', () => {
    state.value = { isLoading: true }
    const { unmount } = page(<QueuesPage />)
    expect(screen.getByRole('status', { name: 'loading' })).toBeInTheDocument()
    unmount()
    state.value = { error: new Error('boom') }
    page(<QueuesPage />)
    expect(screen.getByText('Could not load queues')).toBeInTheDocument()
  })

  it('pages the work queue, five rows at a time, and puts the full title on hover', () => {
    const work = Array.from({ length: 7 }, (_, n) => ({
      conversation: `c-${n}`, title: `Long title number ${n}`, phase: 'Running', queued: 1, ageSeconds: 10,
    }))
    state.value = { data: queues({ work: work as Queues['work'] }) }
    page(<QueuesPage />)
    const table = () => within(screen.getByRole('table', { name: 'work queue' }))
    expect(table().getAllByRole('row')).toHaveLength(6) // header + 5
    expect(table().getByRole('link', { name: 'Long title number 0' })).toHaveAttribute('title', 'Long title number 0')
    expect(screen.getByRole('button', { name: 'Previous page' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
    expect(table().getAllByRole('row')).toHaveLength(3) // header + 2
    expect(table().getByRole('link', { name: 'Long title number 6' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Next page' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Previous page' }))
    expect(table().getByRole('link', { name: 'Long title number 0' })).toBeInTheDocument()
  })

  it('shows no pager for a single page', () => {
    page(<QueuesPage />)
    expect(screen.queryByRole('button', { name: 'Next page' })).not.toBeInTheDocument()
  })

  it('draws a resolved icon before each conversation title, inheriting the row\'s pipeline as originator when it has one', () => {
    page(<QueuesPage />)
    const titles = document.querySelectorAll('.wk-q-title')
    expect(titles).toHaveLength(2)
    // c-1 carries `pipeline: 'ops'` — the icon call gets an originator, so
    // this is the "inherited from the pipeline" branch, not the
    // conversation's own kind default.
    expect(titles[0].querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.agent)
    // c-2 carries no pipeline — no originator, so this is the conversation
    // kind default.
    expect(titles[1].querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.conversation)
  })

  // TASK 3.1 (separate-member-slot-pool): the members pool renders beside the
  // conversations pool, each labelled by name, each stating its own ceiling.
  it('shows the members pool beside the conversations pool, neither at ceiling', () => {
    state.value = { data: queues({ members: { inUse: 2, max: 5, waiting: 0 } }) }
    page(<QueuesPage />)
    expect(
      screen.getByRole('heading', { name: 'Work queue — Conversations 2/5 slots, 1 waiting · Members 2/5 slots, 0 waiting' }),
    ).toBeInTheDocument()
  })

  it('flags whichever pool is at ceiling, independently of the other', () => {
    state.value = {
      data: queues({
        capacity: { inUse: 5, max: 5, waiting: 3 },
        members: { inUse: 1, max: 5, waiting: 0 },
      }),
    }
    page(<QueuesPage />)
    expect(
      screen.getByRole('heading', {
        name: 'Work queue — Conversations 5/5 slots, 3 waiting — at ceiling · Members 1/5 slots, 0 waiting',
      }),
    ).toBeInTheDocument()
  })

  it('omits the members reading entirely until the backend reports it', () => {
    state.value = { data: queues({ members: undefined }) }
    page(<QueuesPage />)
    expect(screen.getByRole('heading', { name: 'Work queue — Conversations 2/5 slots, 1 waiting' })).toBeInTheDocument()
    expect(screen.queryByText(/Members/)).not.toBeInTheDocument()
  })

  it('names both pools\' env var in the at-ceiling flag, since the row alone does not say which pool it filled', () => {
    state.value = {
      data: queues({
        work: [{ conversation: 'c-3', phase: 'Pending', queued: 1, ageSeconds: 10, stuck: 'at-runtime-ceiling' }],
      }),
    }
    page(<QueuesPage />)
    expect(screen.getByText(/MAX_ACTIVE_CONVERSATIONS/)).toBeInTheDocument()
    expect(screen.getByText(/MAX_ACTIVE_MEMBERS/)).toBeInTheDocument()
  })
})
