import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import type { Queues } from '../../../api/types'
import { BUILTIN_ICONS } from '../../../icons/builtin'
import { QueuesPage } from './Queues'

// A resolved icon before the conversation title, same gap and same fix as
// the workspace look's own `Queues.test.tsx` — a row carrying a pipeline
// inherits that pipeline's icon as its originator, a row without one draws
// the conversation kind default.
vi.mock('../../../model/entityIcon', async (orig) => ({
  ...(await orig<typeof import('../../../model/entityIcon')>()),
  useEntityIcon:
    () =>
    (kind: string, _name?: string, originator?: { kind: string; name?: string }) => {
      if (kind === 'conversation') return originator ? 'aops:agent' : 'aops:conversation'
      return 'aops:pipeline'
    },
}))

function queues(over: Partial<Queues> = {}): Queues {
  return {
    capacity: { inUse: 1, max: 5, waiting: 0 },
    work: [
      { conversation: 'c-1', title: 'Fix the build', pipeline: 'ops', phase: 'Running', queued: 2, ageSeconds: 30 },
      { conversation: 'c-2', phase: 'Pending', queued: 1, ageSeconds: 90 },
    ],
    delivery: [],
    cooldowns: [],
    ...over,
  } as Queues
}

vi.mock('../../../model/queues', async (orig) => ({
  ...(await orig<typeof import('../../../model/queues')>()),
  useQueuesPage: () => ({ data: queues() }),
}))

const page = () => render(<MemoryRouter><QueuesPage /></MemoryRouter>)

describe('classic QueuesPage', () => {
  it("draws a resolved icon before each conversation title, inheriting the row's pipeline as originator when it has one", () => {
    page()
    const work = within(screen.getByRole('grid', { name: 'work queue' }))
    const rows = work.getAllByRole('row')
    // rows[0] is the header.
    expect(within(rows[1]).getByText('Fix the build')).toBeInTheDocument()
    expect(rows[1].querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.agent)
    expect(within(rows[2]).getByText('c-2')).toBeInTheDocument()
    expect(rows[2].querySelector('svg path')?.getAttribute('d')).toBe(BUILTIN_ICONS.conversation)
  })
})
