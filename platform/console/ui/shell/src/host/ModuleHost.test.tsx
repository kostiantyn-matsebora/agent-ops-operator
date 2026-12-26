import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { Manifest, ModuleList } from '@agentops/console-sdk'
import { ModuleHostProvider, useModuleHost, useModuleNav } from './ModuleHost'

// The module list decides what runs (console-modules: "an absent module never loads").

const session = vi.hoisted(() => ({ current: { data: { authenticated: true, canWrite: false } as unknown } }))
vi.mock('@agentops/console-sdk/api/queries', () => ({ useSession: () => session.current }))

const fetchMock = vi.fn()
vi.stubGlobal('fetch', fetchMock)
afterEach(() => {
  fetchMock.mockReset()
  session.current = { data: { authenticated: true, canWrite: false } }
})

const manifest = (id: string): Manifest => ({
  id, sdk: '^1.0.0', permissions: ['read'],
  routes: [{ path: `/${id}`, page: 'Index', permission: 'read' }],
  nav: [{ label: id.toUpperCase(), to: `/${id}`, order: 1 }],
  load: vi.fn(() => Promise.resolve({})),
})

function Probe() {
  const host = useModuleHost()
  const nav = useModuleNav()
  return (
    <p data-testid="probe">
      {host.ready ? 'ready' : 'waiting'}|{host.modules.map((m) => m.id).join(',')}|{host.skipped.map((s) => s.id).join(',')}|
      {nav.map((n) => n.label).join(',')}
    </p>
  )
}

const mount = (manifests: Manifest[], sdkVersion = '1.0.0') =>
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <ModuleHostProvider manifests={manifests} sdkVersion={sdkVersion}>
        <Probe />
      </ModuleHostProvider>
    </QueryClientProvider>,
  )

const served = (...ids: string[]): ModuleList => ({
  sdk: '1.0.0',
  modules: ids.map((id) => ({ id, version: '1.0.0', sdk: '^1.0.0', permissions: ['read'] })),
})
const reply = (body: unknown, status = 200) => Promise.resolve(new Response(JSON.stringify(body), { status }))

describe('the module host', () => {
  it('runs only the modules GET /api/modules names; an omitted one is never loaded', async () => {
    fetchMock.mockReturnValue(reply(served('queues')))
    const [queues, topology] = [manifest('queues'), manifest('topology')]
    mount([queues, topology])
    expect(await screen.findByText('ready|queues||QUEUES')).toBeInTheDocument()
    expect(fetchMock.mock.calls[0][0]).toBe('/api/modules')
    expect(topology.load).not.toHaveBeenCalled()
    expect(queues.load).not.toHaveBeenCalled()
  })

  it('skips a listed module with no manifest and records its id and reason in the browser console', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    fetchMock.mockReturnValue(reply(served('queues', 'ghost')))
    mount([manifest('queues')])
    expect(await screen.findByText('ready|queues|ghost|QUEUES')).toBeInTheDocument()
    expect(warn).toHaveBeenCalledWith(expect.stringMatching(/"ghost" skipped: .*no manifest/))
    warn.mockRestore()
  })

  it('refuses a module whose SDK range excludes the shell’s, and keeps running', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    fetchMock.mockReturnValue(reply(served('queues')))
    mount([manifest('queues')], '2.0.0')
    expect(await screen.findByText('ready||queues|')).toBeInTheDocument()
    expect(warn).toHaveBeenCalledWith(expect.stringContaining('module queues needs SDK ^1.0.0 but the shell provides 2.0.0'))
    warn.mockRestore()
  })

  it('does not ask for the list before login', () => {
    session.current = { data: { authenticated: false, canWrite: false } }
    mount([manifest('queues')])
    expect(fetchMock).not.toHaveBeenCalled()
    expect(screen.getByText('waiting|||')).toBeInTheDocument()
  })

  it('degrades to no modules, said in the console, when the list cannot be read', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    fetchMock.mockReturnValue(reply({ error: 'down' }, 503))
    mount([manifest('queues')])
    expect(await screen.findByText('ready|||')).toBeInTheDocument()
    expect(warn).toHaveBeenCalledWith(expect.stringContaining('the module list could not be read (down)'))
    warn.mockRestore()
  })
})
