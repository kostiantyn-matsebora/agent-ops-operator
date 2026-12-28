import { describe, expect, it, vi } from 'vitest'
import type { Manifest, ModuleList } from '@agentops/console-sdk'
import { can, navOf, pagesOf, resolveModules, routesOf } from './loader'

const manifest = (id: string, over: Partial<Manifest> = {}): Manifest => ({
  id,
  routes: [{ path: `/${id}`, page: 'Index', permission: 'read' }],
  nav: [{ label: id, to: `/${id}`, order: 10 }],
  permissions: ['read'],
  sdk: '^1.0.0',
  load: vi.fn(() => Promise.resolve({})),
  ...over,
})

const list = (...ids: string[]): ModuleList => ({
  sdk: '1.4.0',
  modules: ids.map((id) => ({ id, version: '1.0.0', sdk: '^1.0.0', permissions: ['read'] })),
})

describe('resolveModules', () => {
  it('accepts a listed module whose manifest the build holds, in the list’s order', () => {
    const r = resolveModules({ list: list('b', 'a'), manifests: [manifest('a'), manifest('b')], sdkVersion: '1.4.0', warn: vi.fn() })
    expect(r.accepted.map((m) => m.id)).toEqual(['b', 'a'])
    expect(r.skipped).toEqual([])
  })

  it('skips a listed module with no manifest and names the id and the reason in the console', () => {
    const warn = vi.fn()
    const r = resolveModules({ list: list('queues', 'ghost'), manifests: [manifest('queues')], sdkVersion: '1.4.0', warn })
    expect(r.accepted.map((m) => m.id)).toEqual(['queues'])
    expect(r.skipped).toEqual([{ id: 'ghost', reason: expect.stringContaining('no manifest') }])
    expect(warn).toHaveBeenCalledTimes(1)
    expect(warn.mock.calls[0][0]).toMatch(/"ghost".*no manifest/)
  })

  it('logs to console.warn by default', () => {
    const spy = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    resolveModules({ list: list('ghost'), manifests: [], sdkVersion: '1.0.0' })
    expect(spy).toHaveBeenCalledWith(expect.stringContaining('"ghost"'))
    spy.mockRestore()
  })

  it('refuses a module whose SDK range excludes the shell’s, naming the module and both versions', () => {
    const warn = vi.fn()
    const r = resolveModules({ list: list('x'), manifests: [manifest('x', { sdk: '^2.0.0' })], sdkVersion: '1.4.0', warn })
    expect(r.accepted).toEqual([])
    expect(r.skipped[0].reason).toBe('module x needs SDK ^2.0.0 but the shell provides 1.4.0')
    expect(warn.mock.calls[0][0]).toContain('x')
  })

  it('never touches a manifest the list omits: its load is not called', () => {
    const omitted = manifest('topology')
    const listed = manifest('queues')
    const r = resolveModules({ list: list('queues'), manifests: [listed, omitted], sdkVersion: '1.4.0', warn: vi.fn() })
    expect(r.accepted).toEqual([listed])
    expect(omitted.load).not.toHaveBeenCalled()
    expect(listed.load).not.toHaveBeenCalled() // resolving loads nothing either
  })
})

describe('permissions', () => {
  const read = { authenticated: true, canWrite: false }
  const write = { authenticated: true, canWrite: true }

  it('reads from the session and infers nothing: write is the session’s own flag', () => {
    expect(can(read, 'read')).toBe(true)
    expect(can(read, 'write')).toBe(false)
    expect(can(write, 'write')).toBe(true)
    expect(can({ authenticated: false, canWrite: true }, 'read')).toBe(false)
    expect(can(undefined, 'read')).toBe(false)
  })

  it('hides a route and a nav entry whose permission the session lacks', () => {
    const m = manifest('conversations', {
      routes: [
        { path: '/conversations', page: 'List', permission: 'read' },
        { path: '/conversations/new', page: 'New', permission: 'write' },
      ],
      nav: [
        { label: 'Conversations', to: '/conversations', order: 1 },
        { label: 'Bulk', to: '/conversations/bulk', order: 2, permission: 'write' },
      ],
    })
    expect(routesOf([m], read).map((r) => r.path)).toEqual(['/conversations'])
    expect(routesOf([m], write).map((r) => r.path)).toEqual(['/conversations', '/conversations/new'])
    expect(navOf([m], read).map((n) => n.label)).toEqual(['Conversations'])
    expect(navOf([m], write).map((n) => n.label)).toEqual(['Conversations', 'Bulk'])
  })
})

describe('navigation', () => {
  it('comes from manifests alone, by order, ties kept in list order', () => {
    const a = manifest('a', { nav: [{ label: 'A', to: '/a', order: 5 }] })
    const b = manifest('b', { nav: [{ label: 'B1', to: '/b', order: 1 }, { label: 'B2', to: '/b2', order: 5 }] })
    expect(navOf([a, b], { authenticated: true, canWrite: false }).map((n) => [n.module, n.label])).toEqual([
      ['b', 'B1'], ['a', 'A'], ['b', 'B2'],
    ])
    expect(navOf([], { authenticated: true, canWrite: false })).toEqual([])
  })
})

describe('the seam', () => {
  it('reaches a module only through load()', async () => {
    const m = manifest('q')
    await pagesOf(m)
    expect(m.load).toHaveBeenCalledTimes(1)
  })
})
