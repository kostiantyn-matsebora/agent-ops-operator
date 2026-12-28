import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import type { Manifest } from '@agentops/console-sdk'
import { moduleRouteElements } from './ModuleRoute'

const session = { authenticated: true, canWrite: false }

function manifest(id: string, load: Manifest['load'], over: Partial<Manifest> = {}): Manifest {
  return {
    id, sdk: '^1.0.0', permissions: ['read'], nav: [],
    routes: [{ path: `/${id}`, page: 'Index', permission: 'read' }],
    load, ...over,
  }
}

const mount = (modules: Manifest[], at: string) =>
  render(
    <MemoryRouter initialEntries={[at]}>
      <Routes>
        {moduleRouteElements(modules, session)}
        <Route path="*" element={<p>not found</p>} />
      </Routes>
    </MemoryRouter>,
  )

describe('a module route', () => {
  it('fetches the module only when its route is first opened', async () => {
    const a = vi.fn(() => Promise.resolve({ Index: () => <p>a page</p> }))
    const b = vi.fn(() => Promise.resolve({ Index: () => <p>b page</p> }))
    mount([manifest('a', a), manifest('b', b)], '/a')
    expect(await screen.findByText('a page')).toBeInTheDocument()
    expect(a).toHaveBeenCalledTimes(1)
    expect(b).not.toHaveBeenCalled()
  })

  it('has no route for a page the manifest does not declare', () => {
    const load = vi.fn(() => Promise.resolve({ Index: () => <p>x</p>, Hidden: () => <p>hidden</p> }))
    mount([manifest('a', load)], '/a/hidden')
    expect(screen.getByText('not found')).toBeInTheDocument()
    expect(load).not.toHaveBeenCalled()
  })

  it('names the module and the reason when its chunk cannot be fetched, and other routes still open', async () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const broken = vi.fn(() => Promise.reject(new Error('chunk 404')))
    const ok = vi.fn(() => Promise.resolve({ Index: () => <p>fine</p> }))
    const modules = [manifest('broken', broken), manifest('ok', ok)]
    const first = mount(modules, '/broken')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The broken module failed to load')
    expect(alert).toHaveTextContent('chunk 404')
    first.unmount()
    mount(modules, '/ok')
    expect(await screen.findByText('fine')).toBeInTheDocument()
    spy.mockRestore()
  })

  it('recovers on Try again after a failed chunk load', async () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    let calls = 0
    const flaky = vi.fn(() => {
      calls += 1
      return calls === 1
        ? Promise.reject(new Error('chunk 404'))
        : Promise.resolve({ Index: () => <p>recovered</p> })
    })
    mount([manifest('flaky', flaky)], '/flaky')
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('chunk 404')
    fireEvent.click(screen.getByRole('button', { name: /try again/i }))
    expect(await screen.findByText('recovered')).toBeInTheDocument()
    expect(flaky).toHaveBeenCalledTimes(2)
    spy.mockRestore()
  })

  it('contains a module that throws while rendering', async () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const boom = () => {
      throw new Error('kaboom')
    }
    mount([manifest('bad', () => Promise.resolve({ Index: boom }))], '/bad')
    expect(await screen.findByRole('alert')).toHaveTextContent('The bad module failed to load. kaboom')
    spy.mockRestore()
  })

  it('names a page the module’s load does not provide', async () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    mount([manifest('p', () => Promise.resolve({}))], '/p')
    expect(await screen.findByRole('alert')).toHaveTextContent('does not provide the page "Index"')
    spy.mockRestore()
  })

  it('hides a write route from a session that cannot write', () => {
    const load = vi.fn(() => Promise.resolve({ Index: () => <p>w</p> }))
    mount([manifest('w', load, { routes: [{ path: '/w', page: 'Index', permission: 'write' }] })], '/w')
    expect(screen.getByText('not found')).toBeInTheDocument()
    expect(load).not.toHaveBeenCalled()
  })
})
