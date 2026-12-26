import { beforeEach, describe, expect, it } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { LookEntry } from '../registry'
import { LOOK_STORAGE_KEY, useLookStore, LookContext } from '@agentops/console-sdk'
import { LookSwitcher } from './LookSwitcher'

const looks: LookEntry[] = [
  { id: 'first', label: 'First', load: () => Promise.reject(new Error('not loaded here')) },
  { id: 'workspace', label: 'Workspace', load: () => Promise.reject(new Error('not loaded here')) },
  { id: 'third', label: 'Third', load: () => Promise.reject(new Error('not loaded here')) },
]

const mount = (active: string) =>
  render(
    <LookContext.Provider value={{ active, looks }}>
      <LookSwitcher />
    </LookContext.Provider>,
  )

beforeEach(() => {
  localStorage.clear()
  useLookStore.setState({ choice: undefined, forced: undefined })
})

describe('the look switcher', () => {
  it('lists every registered look by its label', () => {
    mount('first')
    const select = screen.getByRole('combobox', { name: 'Look' })
    expect(within(select).getAllByRole('option').map((o) => o.textContent)).toEqual(['First', 'Workspace', 'Third'])
  })

  it('marks the active look', () => {
    mount('workspace')
    expect(screen.getByRole('combobox', { name: 'Look' })).toHaveValue('workspace')
    expect(screen.getByRole('option', { name: 'Workspace' })).toHaveProperty('selected', true)
    expect(screen.getByTestId('look-switcher')).toHaveAttribute('data-active', 'workspace')
  })

  it('stores a choice, ending a URL override', async () => {
    mount('first')
    useLookStore.getState().force('first')
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Look' }), 'Workspace')
    expect(useLookStore.getState()).toMatchObject({ choice: 'workspace', forced: undefined })
    expect(JSON.parse(localStorage.getItem(LOOK_STORAGE_KEY)!).state.choice).toBe('workspace')
  })

  it('is absent while one look is registered, and appears when a second is', () => {
    const [first, second] = looks
    const { rerender } = render(
      <LookContext.Provider value={{ active: first.id, looks: [first] }}>
        <LookSwitcher />
      </LookContext.Provider>,
    )
    expect(screen.queryByTestId('look-switcher')).toBeNull()
    expect(screen.queryByRole('combobox', { name: 'Look' })).toBeNull()
    rerender(
      <LookContext.Provider value={{ active: first.id, looks: [first, second] }}>
        <LookSwitcher />
      </LookContext.Provider>,
    )
    expect(screen.getByRole('combobox', { name: 'Look' })).toBeInTheDocument()
  })

  it('offers no look with no provider: the registry is the shell\u2019s to provide', () => {
    render(<LookSwitcher />)
    expect(screen.queryAllByRole('option')).toHaveLength(0)
  })
})
