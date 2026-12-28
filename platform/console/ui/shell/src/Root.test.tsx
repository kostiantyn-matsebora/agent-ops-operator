import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import userEvent from '@testing-library/user-event'
import { BUILD_DEFAULT_LOOK, type LookEntry, type LookModule } from './looks/registry'
import { LookSwitcher } from './looks/shared/LookSwitcher'
import { Root } from './Root'
import {
  DEFAULT_THEME, LOOK_STORAGE_KEY, THEME_STORAGE_KEY, useLookStore, usePaletteStore, type Theme,
} from '@agentops/console-sdk'
import { ThemeSelect } from './looks/shared/ThemeSelect'

// The root resolves the look and loads ONLY that look's module. Two test looks
// with spy loaders stand in for the registry, so the assertion is on which
// loader ran, not on bundle names.

const session = vi.hoisted(() => ({ current: { isLoading: false, data: {} as { defaultLook?: string; defaultTheme?: string } | undefined } }))
vi.mock('@agentops/console-sdk/api/queries', () => ({ useSession: () => session.current }))

const moduleFor = (id: string): LookModule => ({
  Shell: () => (
    <div>
      <p>{id} look</p>
      <LookSwitcher />
    </div>
  ),
})

let looks: LookEntry[]
beforeEach(() => {
  localStorage.clear()
  useLookStore.setState({ choice: undefined, forced: undefined })
  document.documentElement.removeAttribute('data-look')
  session.current = { isLoading: false, data: {} }
  looks = ['alpha', 'beta'].map((id) => ({
    id,
    label: id.toUpperCase(),
    load: vi.fn(() => Promise.resolve(moduleFor(id))),
  }))
})

const [alpha, beta] = [0, 1]
const mount = () =>
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <Root looks={looks} buildDefault="alpha" />
    </QueryClientProvider>,
  )

describe('only the active look loads', () => {
  it('loads the build default alone when nothing names a look', async () => {
    mount()
    expect(await screen.findByText('alpha look')).toBeInTheDocument()
    expect(looks[alpha].load).toHaveBeenCalledTimes(1)
    expect(looks[beta].load).not.toHaveBeenCalled()
    expect(document.documentElement.getAttribute('data-look')).toBe('alpha')
  })

  it('loads the stored look alone', async () => {
    useLookStore.getState().choose('beta')
    mount()
    expect(await screen.findByText('beta look')).toBeInTheDocument()
    expect(looks[alpha].load).not.toHaveBeenCalled()
    expect(document.documentElement.getAttribute('data-look')).toBe('beta')
  })
})

describe('the resolution, through the root', () => {
  it('opens in the install default when the viewer chose nothing', async () => {
    session.current = { isLoading: false, data: { defaultLook: 'beta' } }
    mount()
    expect(await screen.findByText('beta look')).toBeInTheDocument()
    expect(looks[alpha].load).not.toHaveBeenCalled()
  })

  it('lets the viewer’s choice win over the install', async () => {
    session.current = { isLoading: false, data: { defaultLook: 'beta' } }
    useLookStore.getState().choose('alpha')
    mount()
    expect(await screen.findByText('alpha look')).toBeInTheDocument()
  })

  it('pins a look from the URL without overwriting the stored choice', async () => {
    useLookStore.getState().choose('beta')
    useLookStore.getState().force('alpha')
    mount()
    expect(await screen.findByText('alpha look')).toBeInTheDocument()
    expect(JSON.parse(localStorage.getItem(LOOK_STORAGE_KEY)!).state.choice).toBe('beta')
  })

  it('waits for the session before letting the install decide, loading nothing meanwhile', () => {
    session.current = { isLoading: true, data: undefined }
    const { container } = mount()
    expect(container).toBeEmptyDOMElement()
    expect(looks[alpha].load).not.toHaveBeenCalled()
    expect(looks[beta].load).not.toHaveBeenCalled()
  })

  it('does not wait for the session when the viewer already chose', async () => {
    session.current = { isLoading: true, data: undefined }
    useLookStore.getState().choose('beta')
    mount()
    expect(await screen.findByText('beta look')).toBeInTheDocument()
  })

  it('replaces a stored look this build no longer registers', async () => {
    useLookStore.getState().choose('retired')
    mount()
    expect(await screen.findByText('alpha look')).toBeInTheDocument()
    expect(useLookStore.getState().choice).toBeUndefined()
    expect(JSON.parse(localStorage.getItem(LOOK_STORAGE_KEY)!).state.choice).toBeUndefined()
  })
})

describe('a first visit', () => {
  // No query, no stored choice, no install default, and Root's own default
  // parameter left untouched — task 7.4's claim that this resolves to
  // workspace, the real BUILD_DEFAULT_LOOK, not a test override.
  it('opens in the build default look, workspace', async () => {
    const firstVisitLooks: LookEntry[] = ['workspace'].map((id) => ({
      id, label: id, load: vi.fn(() => Promise.resolve(moduleFor(id))),
    }))
    session.current = { isLoading: false, data: {} }
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Root looks={firstVisitLooks} />
      </QueryClientProvider>,
    )
    expect(await screen.findByText('workspace look')).toBeInTheDocument()
    expect(document.documentElement.getAttribute('data-look')).toBe('workspace')
    expect(BUILD_DEFAULT_LOOK).toBe('workspace')
  })
})

describe('classic, a look this build no longer registers', () => {
  const only = (): LookEntry[] =>
    ['workspace'].map((id) => ({ id, label: id, load: vi.fn(() => Promise.resolve(moduleFor(id))) }))
  const open = () => {
    session.current = { isLoading: false, data: {} }
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Root looks={only()} />
      </QueryClientProvider>,
    )
  }

  it('replaces a stored choice of classic and opens workspace', async () => {
    useLookStore.getState().choose('classic')
    open()
    expect(await screen.findByText('workspace look')).toBeInTheDocument()
    expect(useLookStore.getState().choice).toBeUndefined()
    expect(JSON.parse(localStorage.getItem(LOOK_STORAGE_KEY)!).state.choice).toBeUndefined()
    expect(document.documentElement.getAttribute('data-look')).toBe('workspace')
  })

  it('falls ?look=classic through to workspace and drops the stale stored value', async () => {
    useLookStore.getState().choose('classic')
    useLookStore.getState().force('classic')
    open()
    expect(await screen.findByText('workspace look')).toBeInTheDocument()
    expect(useLookStore.getState().choice).toBeUndefined()
    expect(screen.queryByLabelText('Look')).toBeNull()
  })
})

describe('switching', () => {
  it('applies the chosen look without a reload, and persists it', async () => {
    mount()
    await screen.findByText('alpha look')
    await userEvent.selectOptions(screen.getByLabelText('Look'), 'beta')
    expect(await screen.findByText('beta look')).toBeInTheDocument()
    expect(document.documentElement.getAttribute('data-look')).toBe('beta')
    expect(JSON.parse(localStorage.getItem(LOOK_STORAGE_KEY)!).state.choice).toBe('beta')
    expect(looks[beta].load).toHaveBeenCalledTimes(1)
  })
})

describe('the theme, apart from the colour scheme and the look', () => {
  const dusk: Theme = { ...DEFAULT_THEME, id: 'dusk', label: 'Dusk' }
  const themes = [DEFAULT_THEME, dusk]
  const themed = (
    <QueryClientProvider client={new QueryClient()}>
      <Root
        looks={[{ id: 'alpha', label: 'A', load: () => Promise.resolve({ Shell: () => <div><p>alpha look</p><ThemeSelect /></div> }) }]}
        buildDefault="alpha"
        themes={themes}
      />
    </QueryClientProvider>
  )
  const attr = () => document.documentElement.getAttribute('data-palette')

  beforeEach(() => {
    usePaletteStore.setState({ choice: undefined, forced: undefined })
    document.documentElement.classList.remove('pf-v6-theme-dark')
  })

  it('applies the install default, and the viewer’s choice outranks it', async () => {
    session.current = { isLoading: false, data: { defaultTheme: 'dusk' } }
    const { unmount } = render(themed)
    await screen.findByText('alpha look')
    expect(attr()).toBe('dusk')
    unmount()
    usePaletteStore.getState().choose('default')
    render(themed)
    await screen.findByText('alpha look')
    expect(attr()).toBe('default')
  })

  it('pins a theme from the URL for one load, leaving the stored choice', async () => {
    usePaletteStore.getState().choose('default')
    usePaletteStore.getState().force('dusk')
    render(themed)
    await screen.findByText('alpha look')
    expect(attr()).toBe('dusk')
    expect(JSON.parse(localStorage.getItem(THEME_STORAGE_KEY)!).state.choice).toBe('default')
  })

  it('replaces a stored theme this build does not register, and shows the install default', async () => {
    session.current = { isLoading: false, data: { defaultTheme: 'dusk' } }
    usePaletteStore.getState().choose('retired')
    render(themed)
    await screen.findByText('alpha look')
    expect(attr()).toBe('dusk')
    expect(usePaletteStore.getState().choice).toBeUndefined()
  })

  it('switches without a reload and leaves the scheme and the look alone', async () => {
    document.documentElement.classList.add('pf-v6-theme-dark')
    render(themed)
    await screen.findByText('alpha look')
    await userEvent.selectOptions(screen.getByLabelText('Theme'), 'dusk')
    expect(attr()).toBe('dusk')
    expect(document.documentElement.classList.contains('pf-v6-theme-dark')).toBe(true)
    expect(document.documentElement.getAttribute('data-look')).toBe('alpha')
    expect(JSON.parse(localStorage.getItem(THEME_STORAGE_KEY)!).state.choice).toBe('dusk')
  })

  it('shows no control while one theme is registered', async () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Root
          looks={[{ id: 'alpha', label: 'A', load: () => Promise.resolve({ Shell: () => <div><p>alpha look</p><ThemeSelect /></div> }) }]}
          buildDefault="alpha"
        />
      </QueryClientProvider>,
    )
    await screen.findByText('alpha look')
    expect(screen.queryByLabelText('Theme')).toBeNull()
  })
})
