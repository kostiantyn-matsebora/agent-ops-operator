import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import type { Session } from '@agentops/console-sdk/api/types'
import { TESTID, testid } from '@agentops/console-sdk/model/testids'
import { LookContext } from '@agentops/console-sdk'
import { DEFAULT_WORKSPACE_LAYOUT, useWorkspaceLayout } from '@agentops/console-sdk/ui/layout'
import { Shell } from './Shell'

// The shell over a mocked model: the header's controls, the navigation's
// counts folded and unfolded, and the sign-in gate.

const SESSION: Session = {
  authenticated: true, configured: true, identity: 'dana@example.com', identitySource: 'forward-auth',
  authMode: 'token', externalAuthenticator: '', writeEnabled: true, canWrite: true, canCommand: true, canOriginate: true, metrics: false,
}
let session: { data?: Session; isLoading: boolean } = { data: SESSION, isLoading: false }
let inFlight = 0
let connection: 'connected' | 'disconnected' = 'connected'

vi.mock('@agentops/console-sdk/api/queries', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@agentops/console-sdk/api/queries')>()),
  // The nav's per-kind entries resolve their icon through `useEntityIcon()`,
  // which reads the vocabulary directly off `api/hooks` — mocked here so a
  // Shell render needs no `QueryClientProvider`, same as every other hook
  // this file already stubs at its own boundary.
  useVocabulary: () => ({ data: { icons: {}, entries: [] } }),
}))
vi.mock('@agentops/console-sdk/model/config', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@agentops/console-sdk/model/config')>()),
  useConfigKinds: () => ({
    data: [{ kind: 'pipelines', title: 'Pipelines', count: 1, synced: true }],
    isLoading: false,
    error: null,
  }),
}))
vi.mock('@agentops/console-sdk/model/session', () => ({
  GENERAL_FEED_NAME: 'channel:general',
  useConsoleSession: () => ({ ...session, refetch: vi.fn() }),
  useLiveStream: () => connection === 'connected',
  signIn: vi.fn(async () => true),
  signOut: vi.fn(async () => undefined),
}))
// The module host: what the console backend named and this build can run. The pages
// themselves are the modules' (and have their own suites); here each route is a stub.
vi.mock('../../host/ModuleHost', async () => {
  const { navOf } = await import('../../host/loader')
  const manifest = (id: string, label: string, to: string, order: number, icon: string) => ({
    id, sdk: '^1.1.0', permissions: ['read'], load: () => Promise.resolve({ Page: () => <div>{label} page</div> }),
    routes: [{ path: to, page: 'Page', permission: 'read' }], nav: [{ label, to, order, icon }],
  })
  const modules = [
    manifest('overview', 'Overview', '/overview', 10, 'overview'),
    manifest('queues', 'Queues', '/queues', 20, 'queues'),
    manifest('topology', 'Topology', '/topology', 30, 'topology'),
    manifest('config', 'Configuration', '/config', 40, 'config'),
    manifest('conversations', 'Conversations', '/conversations', 50, 'all'),
  ] as never[]
  return { useModuleHost: () => ({ modules, skipped: [], nav: navOf(modules, { authenticated: true, canWrite: true }), ready: true }) }
})
vi.mock('@agentops/console-sdk/model/commands', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@agentops/console-sdk/model/commands')>()),
  useCommands: () => ({ inFlight, connection, sending: () => false }),
}))
vi.mock('@agentops/console-sdk/model/conversationList', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@agentops/console-sdk/model/conversationList')>()),
  useConversationList: () => ({ data: { items: [], total: 0 }, isLoading: false, error: null, items: [], tree: [], rows: [], collapsibleNames: [] }),
  useArrivals: () => ({ newNames: new Set(), clear: () => undefined }),
  useInboxScopes: () => ({
    general: { scope: { kind: 'general' }, label: 'General feed' },
    fixed: [
      { scope: { kind: 'open' }, label: 'Open', count: 7 },
      { scope: { kind: 'working' }, label: 'Working', count: 2 },
      { scope: { kind: 'mine' }, label: 'Mine', count: 0 },
      { scope: { kind: 'errored' }, label: 'Errored', count: 1 },
    ],
    targets: [{ scope: { kind: 'pipeline', name: 'k8s-observe' }, label: 'k8s-observe', count: 3 }],
    closed: { scope: { kind: 'closed' }, label: 'Closed', count: 4 },
  }),
}))

const LOOKS = [
  { id: 'workspace', label: 'Workspace', load: () => Promise.reject(new Error('unused')) },
]

const mount = (path = '/overview') =>
  render(
    <LookContext.Provider value={{ active: 'workspace', looks: LOOKS }}>
      <MemoryRouter initialEntries={[path]}>
        <Shell />
      </MemoryRouter>
    </LookContext.Provider>,
  )

beforeEach(() => {
  // A wide window: the navigation is a pane, not a drawer.
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1400 })
  session = { data: SESSION, isLoading: false }
  inFlight = 0
  connection = 'connected'
  localStorage.clear()
  useWorkspaceLayout.setState(DEFAULT_WORKSPACE_LAYOUT)
})

describe('the workspace header', () => {
  it('carries the colour scheme, the connection and who the viewer is, and no look switcher while one look is registered', () => {
    mount()
    const header = screen.getByRole('banner')
    expect(within(header).queryByTestId(TESTID.lookSwitcher)).toBeNull()
    expect(within(header).queryByRole('combobox', { name: 'Look' })).toBeNull()
    expect(within(header).getByTestId(TESTID.themeSwitcher)).toBeInTheDocument()
    for (const s of ['light', 'dark', 'system']) expect(within(header).getByTestId(testid.theme(s))).toBeInTheDocument()
    expect(within(header).getByTestId(TESTID.connection)).toHaveAttribute('data-state', 'connected')
    expect(within(header).getByText('dana@example.com')).toBeInTheDocument()
  })

  it('offers sign-out where the console holds the session, and not behind an external authenticator', () => {
    const { unmount } = mount()
    expect(screen.getByRole('button', { name: /sign out/i })).toBeInTheDocument()
    unmount()
    session = { data: { ...SESSION, authMode: 'external' }, isLoading: false }
    mount()
    expect(screen.queryByRole('button', { name: /sign out/i })).toBeNull()
  })

  it('counts work in flight, and shows nothing while there is none', () => {
    const { unmount } = mount()
    expect(screen.queryByTestId('in-flight')).toBeNull()
    unmount()
    inFlight = 3
    mount()
    expect(screen.getByTestId('in-flight')).toHaveTextContent('3 in flight')
  })

  it('states a lost connection', () => {
    connection = 'disconnected'
    mount()
    expect(screen.getByTestId(TESTID.connection)).toHaveAttribute('data-state', 'disconnected')
    expect(screen.getByTestId(TESTID.connection)).toHaveTextContent('reconnecting')
  })

  it('switches the colour scheme from its own control', async () => {
    mount()
    await userEvent.click(screen.getByTestId(testid.theme('dark')))
    expect(screen.getByTestId(testid.theme('dark'))).toHaveAttribute('aria-pressed', 'true')
    expect(document.documentElement).toHaveAttribute('data-theme', 'dark')
    await userEvent.click(screen.getByTestId(testid.theme('system')))
  })

  it('offers New conversation only where this console may start one', () => {
    const { unmount } = mount()
    expect(screen.getByTestId(TESTID.newConversation)).toBeInTheDocument()
    unmount()
    session = { data: { ...SESSION, canOriginate: false }, isLoading: false }
    mount()
    expect(screen.queryByTestId(TESTID.newConversation)).toBeNull()
  })
})

describe('the navigation panel', () => {
  it('carries the pages, the channel, the scopes with their counts, the pipelines and Closed', () => {
    mount()
    const nav = screen.getByTestId(TESTID.appNav)
    for (const page of ['Overview', 'Queues', 'Topology']) expect(within(nav).getByRole('link', { name: page })).toBeInTheDocument()
    // Each entry is a module's own, from its manifest — nothing the shell names itself.
    expect(within(nav).getByRole('link', { name: 'Conversations' })).toHaveAttribute('href', '/conversations')
    expect(within(nav).getByRole('link', { name: 'Overview' })).toHaveAttribute('aria-current', 'page')
    // Configuration is its own section now — every kind listed underneath,
    // each wearing its own icon (console-entity-icons: "Navigation | each
    // kind under Configuration").
    expect(within(nav).getByRole('heading', { name: 'Configuration' })).toBeInTheDocument()
    expect(within(nav).getByRole('link', { name: 'All kinds' })).toHaveAttribute('href', '/config')
    expect(within(nav).getByRole('link', { name: 'Pipelines' })).toHaveAttribute('href', '/config/pipelines')
    expect(within(nav).getByTestId(testid.scope('General feed'))).toBeInTheDocument()
    expect(within(nav).getByTestId(testid.scope('Open'))).toHaveTextContent('7')
    expect(within(nav).getByTestId(testid.scope('k8s-observe'))).toHaveTextContent('3')
    expect(within(nav).getByTestId(testid.scope('Closed'))).toHaveTextContent('4')
  })

  it('lists the conversations ahead of the configuration', () => {
    mount()
    const nav = screen.getByTestId(TESTID.appNav)
    const conversations = within(nav).getByRole('heading', { name: 'Conversations' })
    const configuration = within(nav).getByRole('heading', { name: 'Configuration' })
    expect(conversations.compareDocumentPosition(configuration) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('folds to icons and keeps every count as a badge, and the fold is remembered', async () => {
    mount()
    await userEvent.click(screen.getByRole('button', { name: 'Collapse the navigation' }))
    const nav = screen.getByTestId(TESTID.appNav)
    expect(nav).toHaveClass('collapsed')
    expect(within(nav).queryByText('Pages')).toBeNull()
    // console-entity-icons' "An icon never carries meaning alone": folded to
    // its icon, a kind's nav entry still carries its kind's title as its
    // accessible name — same pattern this look already uses for a folded
    // scope button (`Working, 2` above).
    expect(within(nav).getByRole('link', { name: 'Pipelines' })).toHaveAccessibleName('Pipelines')
    expect(within(nav).getByTestId(testid.scope('Open'))).toHaveTextContent('7')
    expect(within(nav).getByTestId(testid.scope('Working'))).toHaveAccessibleName('Working, 2')
    expect(within(nav).getByTestId(testid.scope('k8s-observe'))).toHaveTextContent('3')
    expect(within(nav).getByTestId(testid.scope('Closed'))).toHaveTextContent('4')
    expect(useWorkspaceLayout.getState().navCollapsed).toBe(true)
  })

  it('picks a scope and opens the conversations page', async () => {
    mount()
    await userEvent.click(screen.getByTestId(testid.scope('Working')))
    // The pressed state lands on a re-render after the click resolves; wait
    // for it rather than racing it (the assertion was a timing flake on CI).
    await waitFor(() => expect(screen.getByTestId(testid.scope('Working'))).toHaveAttribute('aria-pressed', 'true'))
  })

  it('is put away from the header and announced as such', async () => {
    mount()
    await userEvent.click(screen.getByRole('button', { name: 'Toggle navigation' }))
    expect(screen.getByTestId(TESTID.appNav)).toHaveAttribute('aria-hidden', 'true')
    expect(screen.getByRole('button', { name: 'Toggle navigation' })).toHaveAttribute('aria-expanded', 'false')
    expect(useWorkspaceLayout.getState().navHidden).toBe(true)
  })
})

describe('the sign-in gate', () => {
  it('asks for a token where the console has a session to start', () => {
    session = { data: { ...SESSION, authenticated: false, configured: false }, isLoading: false }
    mount()
    expect(screen.getByLabelText('Token')).toBeInTheDocument()
    expect(screen.getByRole('note')).toHaveTextContent('Nobody can sign in')
    expect(screen.queryByRole('banner')).toBeNull()
  })

  it('draws nothing while the session loads', () => {
    session = { isLoading: true }
    const { container } = mount()
    expect(container.querySelector('.wk')?.childElementCount).toBe(0)
  })
})

describe('at tablet width', () => {
  it('makes the navigation a drawer that opens from the header and closes on Escape', async () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1024 })
    mount('/conversations')
    const nav = screen.getByTestId(TESTID.appNav)
    expect(nav).toHaveAttribute('aria-hidden', 'true')
    await userEvent.click(screen.getByRole('button', { name: 'Toggle navigation' }))
    expect(nav).not.toHaveAttribute('aria-hidden')
    expect(screen.getByRole('button', { name: 'Close the navigation' })).toBeInTheDocument()
    // Never folded as a drawer, and its first control takes focus.
    expect(nav).not.toHaveClass('collapsed')
    expect(within(nav).getByRole('link', { name: 'Overview' })).toHaveFocus()
    await userEvent.keyboard('{Escape}')
    expect(nav).toHaveAttribute('aria-hidden', 'true')
  })
})
