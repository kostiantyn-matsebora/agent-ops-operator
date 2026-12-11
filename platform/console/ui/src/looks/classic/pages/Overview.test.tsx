import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { ProblemsCard } from './Overview'
import type { Problem } from '../../../api/types'

// A non-pod row's Object cell now draws an EntityName, which resolves
// through `useEntityIcon()` — stub the vocabulary fetch it reads, mutable so
// one test can declare an icon for a specific object.
let vocabularyIcons: Record<string, string> = {}
vi.mock('../../../api/hooks', () => ({
  useVocabulary: () => ({ data: { icons: vocabularyIcons } }),
}))

beforeEach(() => {
  vocabularyIcons = {}
})

// The Problems table drops Problem.since (the condition's lastTransitionTime)
// even though the backend already computes and sorts by it — these pin the
// Since column showing a relative age where the row carries one, and an em
// dash where it does not (pod- and console-derived rows have no condition to
// date).

function problem(over: Partial<Problem> = {}): Problem {
  return { kind: 'pipelines', name: 'nightly', type: 'Ready', source: 'reported', ...over }
}

describe('ProblemsCard', () => {
  it('shows a relative age for a row with since set, and an em dash for one without', () => {
    const since = new Date(Date.now() - 2 * 60 * 60 * 1000).toISOString()
    render(
      <MemoryRouter>
        <ProblemsCard
          problems={[
            problem({ name: 'reported-row', since }),
            problem({ name: 'pod-row', source: 'pod', kind: 'pods' }),
          ]}
        />
      </MemoryRouter>,
    )
    const rows = screen.getAllByRole('row')
    // row[0] is the header
    expect(within(rows[1]).getByText(/ago/)).toBeInTheDocument()
    expect(within(rows[2]).getByText('—')).toBeInTheDocument()
  })

  it("draws the named object's own declared icon, not just its kind default", () => {
    // Pins the lookup key the Object cell's icon resolves by: `apiKind/name`
    // for the OBJECT alone, never the "kind/name" string the cell displays —
    // a regression this exact row caught once already (the display text and
    // the icon-lookup name are two different things EntityIcon takes).
    vocabularyIcons = { 'signalsources/bench-sensors': '🚨' }
    render(
      <MemoryRouter>
        <ProblemsCard problems={[problem({ kind: 'signalsources', name: 'bench-sensors' })]} />
      </MemoryRouter>,
    )
    const rows = screen.getAllByRole('row')
    expect(within(rows[1]).getByText('🚨')).toBeInTheDocument()
  })

  it('still reports nothing to show when there are no problems', () => {
    render(
      <MemoryRouter>
        <ProblemsCard problems={[]} />
      </MemoryRouter>,
    )
    expect(screen.getByText('Nothing is reporting a problem')).toBeInTheDocument()
  })
})
